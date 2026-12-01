// In-process test harness for Sourdine.driver.
//
// Does what coreaudiod does: loads the bundle as a CFPlugIn, asks the factory
// for an AudioServerPlugIn, gives it a fake host, then checks the devices and
// drives simulated IO cycles (no real time, no real audio hardware, no admin
// rights needed).
//
// Usage: sourdine-driver-test /path/to/Sourdine.driver

#include <CoreAudio/AudioServerPlugIn.h>
#include <CoreFoundation/CoreFoundation.h>
#include <CoreFoundation/CFPlugInCOM.h>

#include <atomic>
#include <cmath>
#include <cstdarg>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

// ---------------------------------------------------------------------------
// Tiny test framework

static std::atomic<int> g_failures {0};
static std::atomic<int> g_checks {0};

#define CHECK(cond, ...)                                                       \
    do {                                                                       \
        g_checks++;                                                            \
        if (!(cond)) {                                                         \
            g_failures++;                                                      \
            fprintf(stderr, "FAIL %s:%d: %s: ", __FILE__, __LINE__, #cond);   \
            fprintf(stderr, __VA_ARGS__);                                      \
            fprintf(stderr, "\n");                                             \
        }                                                                      \
    } while (0)

#define REQUIRE(cond, ...)                                                     \
    do {                                                                       \
        CHECK(cond, __VA_ARGS__);                                              \
        if (!(cond)) {                                                         \
            fprintf(stderr, "aborting: required check failed\n");             \
            exit(1);                                                           \
        }                                                                      \
    } while (0)

static void Section(const char* name)
{
    printf("--- %s\n", name);
    fflush(stdout);
}

// ---------------------------------------------------------------------------
// Fake host (what coreaudiod would provide)

static std::mutex g_hostMutex;
static int g_propertiesChanged = 0;
static int g_configChangeRequests = 0;
static std::map<std::string, CFPropertyListRef> g_storage;

static std::string CFToStd(CFStringRef s)
{
    if (!s) {
        return "";
    }
    char buf[1024];
    if (!CFStringGetCString(s, buf, sizeof(buf), kCFStringEncodingUTF8)) {
        return "";
    }
    return buf;
}

static OSStatus Host_PropertiesChanged(AudioServerPlugInHostRef,
    AudioObjectID,
    UInt32 n,
    const AudioObjectPropertyAddress*)
{
    std::lock_guard<std::mutex> l(g_hostMutex);
    g_propertiesChanged += int(n);
    return 0;
}

static OSStatus Host_CopyFromStorage(AudioServerPlugInHostRef,
    CFStringRef key,
    CFPropertyListRef* outData)
{
    std::lock_guard<std::mutex> l(g_hostMutex);
    auto it = g_storage.find(CFToStd(key));
    if (it == g_storage.end()) {
        *outData = nullptr;
        return kAudioHardwareUnknownPropertyError;
    }
    *outData = CFRetain(it->second);
    return 0;
}

static OSStatus Host_WriteToStorage(AudioServerPlugInHostRef, CFStringRef key, CFPropertyListRef data)
{
    std::lock_guard<std::mutex> l(g_hostMutex);
    auto k = CFToStd(key);
    if (g_storage.count(k)) {
        CFRelease(g_storage[k]);
    }
    g_storage[k] = CFRetain(data);
    return 0;
}

static OSStatus Host_DeleteFromStorage(AudioServerPlugInHostRef, CFStringRef key)
{
    std::lock_guard<std::mutex> l(g_hostMutex);
    auto it = g_storage.find(CFToStd(key));
    if (it != g_storage.end()) {
        CFRelease(it->second);
        g_storage.erase(it);
    }
    return 0;
}

static OSStatus Host_RequestDeviceConfigurationChange(AudioServerPlugInHostRef,
    AudioObjectID,
    UInt64,
    void*)
{
    std::lock_guard<std::mutex> l(g_hostMutex);
    g_configChangeRequests++;
    return 0;
}

static AudioServerPlugInHostInterface g_host = {
    Host_PropertiesChanged,
    Host_CopyFromStorage,
    Host_WriteToStorage,
    Host_DeleteFromStorage,
    Host_RequestDeviceConfigurationChange,
};

// ---------------------------------------------------------------------------
// Driver access helpers

static AudioServerPlugInDriverRef g_drv = nullptr;
#define D (*g_drv)

static AudioObjectPropertyAddress Addr(AudioObjectPropertySelector sel,
    AudioObjectPropertyScope scope = kAudioObjectPropertyScopeGlobal)
{
    return {sel, scope, kAudioObjectPropertyElementMain};
}

template <typename T>
static bool GetProp(AudioObjectID obj, AudioObjectPropertySelector sel, T& out,
    AudioObjectPropertyScope scope = kAudioObjectPropertyScopeGlobal)
{
    auto a = Addr(sel, scope);
    if (!D->HasProperty(g_drv, obj, 0, &a)) {
        return false;
    }
    UInt32 size = sizeof(T);
    OSStatus st = D->GetPropertyData(g_drv, obj, 0, &a, 0, nullptr, size, &size, &out);
    return st == 0 && size == sizeof(T);
}

static std::string GetStringProp(AudioObjectID obj, AudioObjectPropertySelector sel)
{
    CFStringRef s = nullptr;
    if (!GetProp(obj, sel, s) || !s) {
        return "<missing>";
    }
    std::string r = CFToStd(s);
    CFRelease(s);
    return r;
}

static std::vector<AudioObjectID> GetIDList(AudioObjectID obj,
    AudioObjectPropertySelector sel,
    AudioObjectPropertyScope scope = kAudioObjectPropertyScopeGlobal)
{
    auto a = Addr(sel, scope);
    UInt32 size = 0;
    if (D->GetPropertyDataSize(g_drv, obj, 0, &a, 0, nullptr, &size) != 0) {
        return {};
    }
    std::vector<AudioObjectID> ids(size / sizeof(AudioObjectID));
    if (ids.empty()) {
        return ids;
    }
    if (D->GetPropertyData(g_drv, obj, 0, &a, 0, nullptr, size, &size, ids.data()) != 0) {
        return {};
    }
    ids.resize(size / sizeof(AudioObjectID));
    return ids;
}

static AudioObjectID TranslateUID(const char* uid)
{
    CFStringRef s = CFStringCreateWithCString(nullptr, uid, kCFStringEncodingUTF8);
    auto a = Addr(kAudioPlugInPropertyTranslateUIDToDevice);
    AudioObjectID id = kAudioObjectUnknown;
    UInt32 size = sizeof(id);
    OSStatus st = D->GetPropertyData(
        g_drv, kAudioObjectPlugInObject, 0, &a, sizeof(s), &s, size, &size, &id);
    CFRelease(s);
    return st == 0 ? id : kAudioObjectUnknown;
}

// ---------------------------------------------------------------------------
// Signal

static constexpr double kRate = 48000.0;

// The test sine: deterministic from the sample time, so the harness can
// recompute exactly what the reader must get.
static float Sine(int64_t t)
{
    return float(0.5 * std::sin(2.0 * M_PI * 440.0 * double(t) / kRate));
}

// ---------------------------------------------------------------------------
// IO cycle helpers (same order of calls as the HAL)

static std::atomic<UInt64> g_cycle {0};

static AudioServerPlugInIOCycleInfo MakeCycle(UInt32 frames, double now, double inTime, double outTime)
{
    AudioServerPlugInIOCycleInfo c;
    memset(&c, 0, sizeof(c));
    c.mIOCycleCounter = ++g_cycle;
    c.mNominalIOBufferFrameSize = frames;
    c.mCurrentTime.mSampleTime = now;
    c.mCurrentTime.mFlags = kAudioTimeStampSampleTimeValid;
    c.mInputTime.mSampleTime = inTime;
    c.mInputTime.mFlags = kAudioTimeStampSampleTimeValid;
    c.mOutputTime.mSampleTime = outTime;
    c.mOutputTime.mFlags = kAudioTimeStampSampleTimeValid;
    return c;
}

static void ZeroTS(AudioObjectID dev, UInt32 client)
{
    Float64 st = 0;
    UInt64 ht = 0, seed = 0;
    OSStatus s = D->GetZeroTimeStamp(g_drv, dev, client, &st, &ht, &seed);
    CHECK(s == 0, "GetZeroTimeStamp status %d", int(s));
    CHECK(seed == 1, "seed %llu", (unsigned long long)seed);
}

// Writer (feed) cycle: ProcessMix + WriteMix at outTime.
static void WriteCycle(AudioObjectID feed, AudioObjectID stream, UInt32 client,
    UInt32 frames, double now, double outTime, const float* data)
{
    ZeroTS(feed, client);
    auto c = MakeCycle(frames, now, now - frames, outTime);
    std::vector<float> buf(data, data + frames);
    const UInt32 ops[] = {kAudioServerPlugInIOOperationProcessMix,
        kAudioServerPlugInIOOperationWriteMix};
    for (UInt32 op : ops) {
        Boolean willDo = false, inPlace = false;
        CHECK(D->WillDoIOOperation(g_drv, feed, client, op, &willDo, &inPlace) == 0, "will");
        if (!willDo) {
            continue;
        }
        CHECK(D->BeginIOOperation(g_drv, feed, client, op, frames, &c) == 0, "begin");
        CHECK(D->DoIOOperation(g_drv, feed, stream, client, op, frames, &c, buf.data(), nullptr) == 0,
            "do");
        CHECK(D->EndIOOperation(g_drv, feed, client, op, frames, &c) == 0, "end");
    }
}

// Reader (mic) cycle: ReadInput + ProcessInput at inTime.
static void ReadCycle(AudioObjectID mic, AudioObjectID stream, UInt32 client,
    UInt32 frames, double now, double inTime, float* out)
{
    ZeroTS(mic, client);
    auto c = MakeCycle(frames, now, inTime, now + frames);
    // Fill with garbage: the driver must overwrite every sample.
    for (UInt32 i = 0; i < frames; i++) {
        out[i] = 12345.0f;
    }
    const UInt32 ops[] = {kAudioServerPlugInIOOperationReadInput,
        kAudioServerPlugInIOOperationProcessInput};
    for (UInt32 op : ops) {
        Boolean willDo = false, inPlace = false;
        CHECK(D->WillDoIOOperation(g_drv, mic, client, op, &willDo, &inPlace) == 0, "will");
        if (!willDo) {
            continue;
        }
        CHECK(D->BeginIOOperation(g_drv, mic, client, op, frames, &c) == 0, "begin");
        CHECK(D->DoIOOperation(g_drv, mic, stream, client, op, frames, &c, out, nullptr) == 0, "do");
        CHECK(D->EndIOOperation(g_drv, mic, client, op, frames, &c) == 0, "end");
    }
}

struct Devices {
    AudioObjectID mic = 0, feed = 0, micStream = 0, feedStream = 0;
};

static void AddClient(AudioObjectID dev, UInt32 id, const char* bundle)
{
    AudioServerPlugInClientInfo info;
    info.mClientID = id;
    info.mProcessID = getpid();
    info.mIsNativeEndian = true;
    info.mBundleID = CFStringCreateWithCString(nullptr, bundle, kCFStringEncodingUTF8);
    CHECK(D->AddDeviceClient(g_drv, dev, &info) == 0, "AddDeviceClient %u", id);
    CFRelease(info.mBundleID);
}

static void RemoveClient(AudioObjectID dev, UInt32 id)
{
    AudioServerPlugInClientInfo info;
    info.mClientID = id;
    info.mProcessID = getpid();
    info.mIsNativeEndian = true;
    info.mBundleID = nullptr;
    CHECK(D->RemoveDeviceClient(g_drv, dev, &info) == 0, "RemoveDeviceClient %u", id);
}

static bool IsRunning(AudioObjectID dev)
{
    UInt32 v = 99;
    GetProp(dev, kAudioDevicePropertyDeviceIsRunning, v);
    return v == 1;
}

// ---------------------------------------------------------------------------
// Simulation of one IO session.
//
// Simulated "now" (in frames on the shared clock) advances. The writer runs
// every Nw frames and writes [now+Nw, now+2Nw) (output time is ahead of now,
// like the HAL does); the reader runs every Nr frames and reads [now-Nr, now)
// (input time is behind now). The writer only writes for sample times in
// writeRanges; everything else must read back as exact silence.

struct Range {
    int64_t from, to; // [from, to)
};

struct SimResult {
    int64_t sineSamples = 0;   // samples that matched the sine (non-silent)
    int64_t silentSamples = 0; // samples that were expected and found silent
    int64_t mismatches = 0;
    int64_t firstWriteWall = -1;
    int64_t firstSineReadWall = -1;
};

static bool InRanges(const std::vector<Range>& rs, int64_t t)
{
    for (auto& r : rs) {
        if (t >= r.from && t < r.to) {
            return true;
        }
    }
    return false;
}

static SimResult Simulate(const Devices& d, UInt32 Nw, UInt32 Nr, int64_t durationFrames,
    const std::vector<Range>& writeRanges, const std::vector<UInt32>& readerClients,
    bool writerRunning = true)
{
    SimResult r;
    std::vector<float> wbuf(Nw), rbuf(Nr);
    int64_t nextW = 0, nextR = Nr; // reader's first cycle needs Nr frames of past
    while (true) {
        const bool doW = writerRunning && nextW <= nextR;
        const int64_t now = doW ? nextW : nextR;
        if (now > durationFrames) {
            break;
        }
        if (doW) {
            const int64_t out = now + Nw;
            bool any = false;
            for (UInt32 i = 0; i < Nw; i++) {
                const int64_t t = out + i;
                const bool w = InRanges(writeRanges, t);
                any = any || w;
                wbuf[i] = w ? Sine(t) : 0.0f;
            }
            // A stopped writer means the app does not call WriteMix at all
            // (HAL stops the cycle); emulate that by skipping the cycle
            // when nothing in this block is in range.
            if (any) {
                // Write only the in-range part, as a real writer that
                // starts/stops mid-buffer would deliver zeros elsewhere.
                // Here we simply write the whole block; out-of-range
                // samples are zeros, and are checked below as "sine=0".
                WriteCycle(d.feed, d.feedStream, 1, Nw, double(now), double(out), wbuf.data());
                if (r.firstWriteWall < 0) {
                    r.firstWriteWall = now;
                }
            }
            nextW += Nw;
        } else {
            const int64_t in = now - Nr;
            for (UInt32 client : readerClients) {
                ReadCycle(d.mic, d.micStream, client, Nr, double(now), double(in), rbuf.data());
                for (UInt32 i = 0; i < Nr; i++) {
                    const int64_t t = in + i;
                    // Expected: the sine if the writer delivered sample t, else silence.
                    // Blocks that were written partially contain zeros outside
                    // the range, so "in range" is the precise expectation.
                    // The writer's first cycle writes at output time Nw, so
                    // sample times below Nw are never written.
                    const bool written = writerRunning && t >= int64_t(Nw) && InRanges(writeRanges, t);
                    const float expect = written ? Sine(t) : 0.0f;
                    if (memcmp(&rbuf[i], &expect, sizeof(float)) != 0) {
                        if (r.mismatches < 5) {
                            fprintf(stderr,
                                "  mismatch Nw=%u Nr=%u client=%u t=%lld got=%.9g want=%.9g\n",
                                Nw, Nr, client, (long long)t, rbuf[i], expect);
                        }
                        r.mismatches++;
                    } else if (expect != 0.0f) {
                        r.sineSamples++;
                        if (r.firstSineReadWall < 0) {
                            r.firstSineReadWall = now;
                        }
                    } else {
                        r.silentSamples++;
                    }
                }
            }
            nextR += Nr;
        }
    }
    return r;
}

static void StartBoth(const Devices& d)
{
    CHECK(D->StartIO(g_drv, d.feed, 1) == 0, "StartIO feed");
    CHECK(D->StartIO(g_drv, d.mic, 2) == 0, "StartIO mic");
}

static void StopBoth(const Devices& d)
{
    CHECK(D->StopIO(g_drv, d.mic, 2) == 0, "StopIO mic");
    CHECK(D->StopIO(g_drv, d.feed, 1) == 0, "StopIO feed");
}

// ---------------------------------------------------------------------------

static void TestProperties(Devices& d)
{
    Section("plug-in object");
    CHECK(GetStringProp(kAudioObjectPlugInObject, kAudioObjectPropertyManufacturer) == "Sourdine",
        "plugin manufacturer=%s",
        GetStringProp(kAudioObjectPlugInObject, kAudioObjectPropertyManufacturer).c_str());

    auto devs = GetIDList(kAudioObjectPlugInObject, kAudioPlugInPropertyDeviceList);
    REQUIRE(devs.size() == 2, "device count %zu", devs.size());

    d.mic = TranslateUID("io.sourdine.mic");
    d.feed = TranslateUID("io.sourdine.feed");
    REQUIRE(d.mic != kAudioObjectUnknown, "mic UID not found");
    REQUIRE(d.feed != kAudioObjectUnknown, "feed UID not found");
    CHECK(d.mic != d.feed, "distinct devices");
    CHECK(TranslateUID("io.sourdine.nope") == kAudioObjectUnknown, "unknown UID must not resolve");
    for (auto id : devs) {
        CHECK(id == d.mic || id == d.feed, "unexpected device %u", id);
    }

    struct Expect {
        AudioObjectID id;
        const char* name;
        const char* uid;
        UInt32 hidden;
        UInt32 canDefault;
        AudioObjectPropertyScope scope;
        UInt32 direction; // 1 input, 0 output
    };
    const Expect exps[] = {
        {d.mic, "Sourdine", "io.sourdine.mic", 0, 1, kAudioObjectPropertyScopeInput, 1},
        {d.feed, "Sourdine Feed", "io.sourdine.feed", 1, 0, kAudioObjectPropertyScopeOutput, 0},
    };

    UInt32 domains[2] = {0, 0};
    UInt32 periods[2] = {0, 0};
    int k = 0;
    for (const auto& e : exps) {
        Section(e.name);
        UInt32 cls = 0;
        CHECK(GetProp(e.id, kAudioObjectPropertyClass, cls) && cls == kAudioDeviceClassID,
            "class");
        CHECK(GetStringProp(e.id, kAudioObjectPropertyName) == e.name, "name=%s",
            GetStringProp(e.id, kAudioObjectPropertyName).c_str());
        CHECK(GetStringProp(e.id, kAudioDevicePropertyDeviceUID) == e.uid, "uid=%s",
            GetStringProp(e.id, kAudioDevicePropertyDeviceUID).c_str());
        CHECK(GetStringProp(e.id, kAudioObjectPropertyManufacturer) == "Sourdine",
            "manufacturer=%s", GetStringProp(e.id, kAudioObjectPropertyManufacturer).c_str());

        UInt32 v = 99;
        CHECK(GetProp(e.id, kAudioDevicePropertyIsHidden, v) && v == e.hidden, "hidden=%u", v);
        v = 99;
        CHECK(GetProp(e.id, kAudioDevicePropertyDeviceIsAlive, v) && v == 1, "alive=%u", v);
        v = 99;
        CHECK(GetProp(e.id, kAudioDevicePropertyTransportType, v) &&
                  v == kAudioDeviceTransportTypeVirtual,
            "transport=%08x", v);
        v = 99;
        CHECK(GetProp(e.id, kAudioDevicePropertyDeviceCanBeDefaultDevice, v, e.scope) &&
                  v == e.canDefault,
            "canBeDefault=%u", v);
        v = 99;
        CHECK(GetProp(e.id, kAudioDevicePropertyDeviceCanBeDefaultSystemDevice, v, e.scope) &&
                  v == 0,
            "canBeDefaultSystem=%u", v);
        CHECK(!IsRunning(e.id), "not running before StartIO");

        Float64 rate = 0;
        CHECK(GetProp(e.id, kAudioDevicePropertyNominalSampleRate, rate) && rate == 48000.0,
            "rate=%f", rate);
        CHECK(GetProp(e.id, kAudioDevicePropertyClockDomain, domains[k]) && domains[k] != 0,
            "clock domain=%u", domains[k]);
        CHECK(GetProp(e.id, kAudioDevicePropertyZeroTimeStampPeriod, periods[k]) && periods[k] > 0,
            "period=%u", periods[k]);

        // Streams: exactly one, in the right direction; none the other way.
        auto in = GetIDList(e.id, kAudioDevicePropertyStreams, kAudioObjectPropertyScopeInput);
        auto out = GetIDList(e.id, kAudioDevicePropertyStreams, kAudioObjectPropertyScopeOutput);
        CHECK(in.size() == (e.direction == 1 ? 1u : 0u), "input streams %zu", in.size());
        CHECK(out.size() == (e.direction == 0 ? 1u : 0u), "output streams %zu", out.size());
        auto all = GetIDList(e.id, kAudioDevicePropertyStreams);
        REQUIRE(all.size() == 1, "streams %zu", all.size());
        AudioObjectID s = all[0];
        if (e.direction == 1) {
            d.micStream = s;
        } else {
            d.feedStream = s;
        }

        UInt32 dir = 99;
        CHECK(GetProp(s, kAudioStreamPropertyDirection, dir) && dir == e.direction, "dir=%u", dir);
        UInt32 active = 0;
        CHECK(GetProp(s, kAudioStreamPropertyIsActive, active) && active == 1, "active");
        for (auto sel : {kAudioStreamPropertyVirtualFormat, kAudioStreamPropertyPhysicalFormat}) {
            AudioStreamBasicDescription f;
            memset(&f, 0, sizeof(f));
            CHECK(GetProp(s, sel, f), "format");
            CHECK(f.mSampleRate == 48000.0, "fmt rate %f", f.mSampleRate);
            CHECK(f.mFormatID == kAudioFormatLinearPCM, "fmt id");
            CHECK((f.mFormatFlags & kAudioFormatFlagIsFloat) != 0, "fmt float flags=%x",
                f.mFormatFlags);
            CHECK(f.mBitsPerChannel == 32, "bits %u", f.mBitsPerChannel);
            CHECK(f.mChannelsPerFrame == 1, "channels %u", f.mChannelsPerFrame);
            CHECK(f.mBytesPerFrame == 4, "bpf %u", f.mBytesPerFrame);
        }

        // (kAudioDevicePropertyStreamConfiguration is computed by the HAL
        // from the stream formats above, so 1 channel there means 1 channel
        // for apps.)

        // IO capabilities.
        Boolean willDo = false, inPlace = false;
        D->WillDoIOOperation(g_drv, e.id, 0, kAudioServerPlugInIOOperationReadInput, &willDo, &inPlace);
        CHECK(bool(willDo) == (e.direction == 1), "WillDo ReadInput=%d", int(willDo));
        D->WillDoIOOperation(g_drv, e.id, 0, kAudioServerPlugInIOOperationWriteMix, &willDo, &inPlace);
        CHECK(bool(willDo) == (e.direction == 0), "WillDo WriteMix=%d", int(willDo));
        k++;
    }

    Section("shared clock");
    CHECK(domains[0] == domains[1], "same clock domain %u vs %u", domains[0], domains[1]);
    CHECK(periods[0] == periods[1], "same zero timestamp period %u vs %u", periods[0], periods[1]);
}

static void TestZeroTimestampsMatch(const Devices& d)
{
    Section("zero timestamps identical on both devices");
    StartBoth(d);
    CHECK(IsRunning(d.mic) && IsRunning(d.feed), "running after StartIO");
    bool same = false;
    for (int attempt = 0; attempt < 5 && !same; attempt++) {
        Float64 s1, s2;
        UInt64 h1, h2, x;
        D->GetZeroTimeStamp(g_drv, d.mic, 2, &s1, &h1, &x);
        D->GetZeroTimeStamp(g_drv, d.feed, 1, &s2, &h2, &x);
        same = (s1 == s2 && h1 == h2);
    }
    CHECK(same, "mic and feed zero timestamps differ");
    // After a short real wait the timeline must not go backwards.
    Float64 s1, s2;
    UInt64 h1, h2, x;
    D->GetZeroTimeStamp(g_drv, d.mic, 2, &s1, &h1, &x);
    std::this_thread::sleep_for(std::chrono::milliseconds(400));
    D->GetZeroTimeStamp(g_drv, d.feed, 1, &s2, &h2, &x);
    CHECK(s2 >= s1 + 16384 && h2 > h1, "clock advanced (%.0f -> %.0f)", s1, s2);
    StopBoth(d);
    CHECK(!IsRunning(d.mic) && !IsRunning(d.feed), "stopped after StopIO");
}

static void TestLoopback(const Devices& d)
{
    const UInt32 sizes[] = {128, 480, 512, 1024};
    const int64_t sec = 48000;
    for (UInt32 Nw : sizes) {
        for (UInt32 Nr : sizes) {
            char title[128];
            snprintf(title, sizeof(title), "loopback writer=%u reader=%u", Nw, Nr);
            Section(title);
            // Fresh IO session every time: also exercises StopIO/StartIO, and
            // the new session's timeline restarts at 0 where the previous
            // session left data -> that data must NOT come back.
            StartBoth(d);
            // Timeline: 0.5 s silence, 2 s sine, 2 s gap (longer than the
            // ring, so naive rings would replay), 1 s sine, then 2 s silence.
            std::vector<Range> w = {{sec / 2, sec / 2 + 2 * sec}, {9 * sec / 2, 11 * sec / 2}};
            auto r = Simulate(d, Nw, Nr, 15 * sec / 2, w, {2});
            CHECK(r.mismatches == 0, "%lld mismatching samples", (long long)r.mismatches);
            const int64_t sineExpected = 3 * sec;
            CHECK(r.sineSamples >= sineExpected - 4096, "sine samples %lld (want ~%lld)",
                (long long)r.sineSamples, (long long)sineExpected);
            CHECK(r.silentSamples > 4 * sec, "silent samples %lld", (long long)r.silentSamples);
            // Latency from first write call to first sine read call, in frames.
            const int64_t lat = r.firstSineReadWall - r.firstWriteWall;
            CHECK(lat > 0 && lat <= int64_t(2 * Nw + 2 * Nr), "latency %lld frames",
                (long long)lat);
            printf("    ok: %lld sine samples bit-exact, %lld silent, first-write-call to first-sine-read-call %lld "
                   "frames\n",
                (long long)r.sineSamples, (long long)r.silentSamples, (long long)lat);
            StopBoth(d);
        }
    }
}

static void TestNoWriter(const Devices& d)
{
    Section("mic alone (feed never started) gives silence");
    // Leave something in the ring from a previous session first.
    StartBoth(d);
    Simulate(d, 512, 512, 48000, {{0, 48000}}, {2});
    StopBoth(d);

    CHECK(D->StartIO(g_drv, d.mic, 2) == 0, "StartIO mic");
    auto r = Simulate(d, 512, 480, 3 * 48000, {}, {2}, /*writerRunning=*/false);
    CHECK(r.mismatches == 0 && r.sineSamples == 0, "mismatches %lld", (long long)r.mismatches);
    CHECK(r.silentSamples > 2 * 48000, "silent %lld", (long long)r.silentSamples);
    CHECK(D->StopIO(g_drv, d.mic, 2) == 0, "StopIO mic");
}

static void TestTwoReaders(const Devices& d)
{
    Section("two apps read the mic at once (no consume-on-read)");
    AddClient(d.mic, 3, "com.example.second");
    StartBoth(d);
    CHECK(D->StartIO(g_drv, d.mic, 3) == 0, "StartIO mic client 3");
    auto r = Simulate(d, 480, 512, 2 * 48000, {{1000, 90000}}, {2, 3});
    CHECK(r.mismatches == 0, "mismatches %lld", (long long)r.mismatches);
    CHECK(r.sineSamples >= 2 * (89000 - 4096), "sine %lld", (long long)r.sineSamples);
    CHECK(D->StopIO(g_drv, d.mic, 3) == 0, "StopIO mic client 3");
    StopBoth(d);
    RemoveClient(d.mic, 3);
}

static void TestFeedStopsMicKeepsRunning(const Devices& d)
{
    Section("writer StopIO while mic keeps running, then writer restarts");
    StartBoth(d);
    // Session part 1: writer active for 1 s.
    auto r1 = Simulate(d, 512, 512, 48000, {{0, 48000}}, {2});
    CHECK(r1.mismatches == 0, "part1 mismatches %lld", (long long)r1.mismatches);
    CHECK(D->StopIO(g_drv, d.feed, 1) == 0, "StopIO feed");
    CHECK(IsRunning(d.mic), "mic still running");

    // Mic keeps reading on the same (still running) timeline for 2 s after
    // the writer is gone: only silence, also once the ring has wrapped.
    std::vector<float> buf(512);
    int64_t bad = 0;
    for (int64_t now = 48000 + 512; now < 3 * 48000; now += 512) {
        ReadCycle(d.mic, d.micStream, 2, 512, double(now), double(now - 512), buf.data());
        for (float v : buf) {
            bad += (v != 0.0f);
        }
    }
    CHECK(bad == 0, "%lld non-silent samples after writer stopped", (long long)bad);

    // Writer comes back on the same timeline (the clock kept running).
    CHECK(D->StartIO(g_drv, d.feed, 1) == 0, "StartIO feed again");
    std::vector<float> w(512);
    int64_t good = 0;
    bad = 0;
    for (int64_t now = 3 * 48000; now < 4 * 48000; now += 512) {
        for (int i = 0; i < 512; i++) {
            w[i] = Sine(now + 512 + i);
        }
        WriteCycle(d.feed, d.feedStream, 1, 512, double(now), double(now + 512), w.data());
        ReadCycle(d.mic, d.micStream, 2, 512, double(now), double(now - 512), buf.data());
        for (int i = 0; i < 512; i++) {
            const int64_t t = now - 512 + i;
            const float expect = (t >= 3 * 48000 + 512) ? Sine(t) : 0.0f;
            if (memcmp(&buf[i], &expect, 4) != 0) {
                bad++;
            } else if (expect != 0.0f) {
                good++;
            }
        }
    }
    CHECK(bad == 0 && good > 40000, "after writer restart: bad=%lld good=%lld", (long long)bad,
        (long long)good);
    StopBoth(d);
}

// Real threads, no simulated ordering: one writer thread, one reader thread
// trailing behind. Mainly for AddressSanitizer / ThreadSanitizer.
static void TestThreads(const Devices& d)
{
    Section("concurrent writer + reader threads");
    StartBoth(d);
    std::atomic<int64_t> written {0};
    std::atomic<bool> done {false};
    const int64_t total = 10 * 48000;
    std::atomic<int64_t> bad {0}, good {0};

    std::thread writer([&] {
        std::vector<float> w(480);
        for (int64_t t = 0; t < total; t += 480) {
            for (int i = 0; i < 480; i++) {
                w[i] = Sine(t + i);
            }
            WriteCycle(d.feed, d.feedStream, 1, 480, double(t), double(t), w.data());
            written.store(t + 480, std::memory_order_release);
            if ((t / 480) % 16 == 0) {
                std::this_thread::yield();
            }
        }
        done = true;
    });
    std::thread reader([&] {
        std::vector<float> r(256);
        int64_t t = 0;
        while (t + 256 <= total) {
            const int64_t wpos = written.load(std::memory_order_acquire);
            if (t + 256 > wpos) {
                std::this_thread::yield();
                continue;
            }
            if (wpos - t > 32768) { // fell too far behind: jump ahead
                t = wpos - 4096;
                continue;
            }
            ReadCycle(d.mic, d.micStream, 2, 256, double(t + 256), double(t), r.data());
            // The writer may have lapped us only if > 65536 frames ahead,
            // which the jump above prevents.
            for (int i = 0; i < 256; i++) {
                const float e = Sine(t + i);
                if (memcmp(&r[i], &e, 4) == 0) {
                    good++;
                } else {
                    bad++;
                }
            }
            t += 256;
        }
    });
    writer.join();
    reader.join();
    CHECK(bad.load() == 0, "threaded: %lld bad samples", (long long)bad.load());
    CHECK(good.load() > 48000, "threaded: only %lld good samples", (long long)good.load());
    printf("    ok: %lld samples checked across threads\n", (long long)good.load());
    StopBoth(d);
}

// ---------------------------------------------------------------------------

int main(int argc, char** argv)
{
    if (argc != 2) {
        fprintf(stderr, "usage: %s /path/to/Sourdine.driver\n", argv[0]);
        return 2;
    }
    setvbuf(stdout, nullptr, _IOLBF, 0);

    Section("load bundle as CFPlugIn (like coreaudiod)");
    CFStringRef path = CFStringCreateWithCString(nullptr, argv[1], kCFStringEncodingUTF8);
    CFURLRef url = CFURLCreateWithFileSystemPath(nullptr, path, kCFURLPOSIXPathStyle, true);
    CFRelease(path);
    CFBundleRef bundle = CFBundleCreate(nullptr, url);
    REQUIRE(bundle, "cannot open bundle %s", argv[1]);
    CHECK(CFToStd(CFBundleGetIdentifier(bundle)) == "io.sourdine.driver", "bundle id");
    auto ver = CFToStd((CFStringRef)CFBundleGetValueForInfoDictionaryKey(
        bundle, CFSTR("CFBundleShortVersionString")));
    CHECK(!ver.empty(), "version");
    printf("    bundle io.sourdine.driver version %s\n", ver.c_str());
    CFRelease(bundle);

    CFPlugInRef plugin = CFPlugInCreate(nullptr, url);
    CFRelease(url);
    REQUIRE(plugin, "CFPlugInCreate failed");
    CFArrayRef factories = CFPlugInFindFactoriesForPlugInTypeInPlugIn(kAudioServerPlugInTypeUUID, plugin);
    REQUIRE(factories && CFArrayGetCount(factories) == 1, "expected 1 AudioServerPlugIn factory");
    CFUUIDRef factory = (CFUUIDRef)CFArrayGetValueAtIndex(factories, 0);
    void* iunknown = CFPlugInInstanceCreate(nullptr, factory, kAudioServerPlugInTypeUUID);
    CFRelease(factories);
    REQUIRE(iunknown, "factory returned NULL");

    IUnknownVTbl** unk = (IUnknownVTbl**)iunknown;
    void* drvPtr = nullptr;
    HRESULT hr = (*unk)->QueryInterface(
        unk, CFUUIDGetUUIDBytes(kAudioServerPlugInDriverInterfaceUUID), &drvPtr);
    REQUIRE(hr == S_OK && drvPtr, "QueryInterface(driver interface) failed");
    g_drv = (AudioServerPlugInDriverRef)drvPtr;
    (*unk)->Release(unk); // drop the factory's reference, keep QI's

    Section("Initialize with fake host");
    REQUIRE(D->Initialize(g_drv, &g_host) == 0, "Initialize failed");

    Devices d;
    TestProperties(d);

    AddClient(d.feed, 1, "io.sourdine.app");
    AddClient(d.mic, 2, "us.zoom.xos");

    TestZeroTimestampsMatch(d);
    TestLoopback(d);
    TestNoWriter(d);
    TestTwoReaders(d);
    TestFeedStopsMicKeepsRunning(d);
    TestThreads(d);

    RemoveClient(d.mic, 2);
    RemoveClient(d.feed, 1);

    Section("shutdown");
    printf("    host saw %d property-change notifications, %d config-change requests\n",
        g_propertiesChanged, g_configChangeRequests);
    D->Release(g_drv);
    // The plug-in is never unloaded by coreaudiod either; keep it loaded.
    (void)plugin;

    printf("\n%d checks, %d failures\n", g_checks.load(), g_failures.load());
    if (g_failures == 0) {
        printf("PASS\n");
        return 0;
    }
    printf("FAIL\n");
    return 1;
}
