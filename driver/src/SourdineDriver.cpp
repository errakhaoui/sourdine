// Sourdine virtual microphone: CoreAudio AudioServerPlugIn.
//
// Two devices share one lock-free ring buffer and one clock:
//
//   "Sourdine Feed" (io.sourdine.feed, hidden, output only)  -- the app writes here
//   "Sourdine"      (io.sourdine.mic,  visible, input only)  -- Zoom/Meet read here
//
// The ring is indexed by absolute sample time on the shared clock. Every slot
// remembers the sample time it was written for (a "tag"). A reader only gets a
// sample if the slot's tag matches the sample time it asks for; anything else
// (never written, written long ago, or written in a previous IO session) reads
// as silence. So there is never a stale loop when the writer stops.
//
// Built on libASPL (MIT). See docs/driver.md.

#include <aspl/Driver.hpp>

#include <CoreAudio/AudioServerPlugIn.h>
#include <mach/mach_time.h>

#include <atomic>
#include <cmath>
#include <cstring>
#include <memory>
#include <mutex>

namespace {

constexpr UInt32 kSampleRate = 48000;
constexpr UInt32 kChannels = 1;

// Ring capacity in frames (power of two). 65536 frames = 1.37 s at 48 kHz:
// far more than any IO buffer, so writer and reader never touch the same slot.
constexpr UInt32 kRingFrames = 1u << 16;
constexpr UInt32 kRingMask = kRingFrames - 1;

// Frames between two zero timestamps (same for both devices).
constexpr UInt32 kZeroTimeStampPeriod = 16384;

// Same clock domain on both devices tells the HAL they never drift apart.
constexpr UInt32 kClockDomain = 0x53524454; // 'SRDT'

constexpr SInt64 kInvalidTag = -1;

// One clock + one ring shared by both devices.
class SharedLoop
{
public:
    SharedLoop()
        : samples_(new std::atomic<Float32>[kRingFrames])
        , tags_(new std::atomic<SInt64>[kRingFrames])
    {
        ClearRing();

        struct mach_timebase_info tb;
        mach_timebase_info(&tb);
        const Float64 hostClockHz = Float64(tb.denom) / Float64(tb.numer) * 1e9;
        hostTicksPerFrame_ = hostClockHz / kSampleRate;
    }

    // Called (under the device's IO mutex) when a device goes from 0 to 1 clients.
    void Start()
    {
        std::lock_guard<std::mutex> lock(mutex_);
        if (running_++ == 0) {
            // Nobody does IO right now, so it is safe to wipe the tags. This
            // also guarantees that a fresh timeline (starting at sample 0
            // again) can never match data from the previous session.
            ClearRing();
            anchorHostTime_.store(mach_absolute_time(), std::memory_order_release);
        }
    }

    // Called when a device goes from 1 to 0 clients.
    void Stop()
    {
        std::lock_guard<std::mutex> lock(mutex_);
        if (running_ > 0) {
            running_--;
        }
    }

    // Real-time safe. Same answer for both devices at the same instant.
    void GetZeroTimeStamp(Float64* outSampleTime, UInt64* outHostTime, UInt64* outSeed) const
    {
        const UInt64 anchor = anchorHostTime_.load(std::memory_order_acquire);
        const UInt64 now = mach_absolute_time();
        const Float64 ticksPerPeriod = hostTicksPerFrame_ * kZeroTimeStampPeriod;

        UInt64 period = 0;
        if (now > anchor) {
            period = UInt64(Float64(now - anchor) / ticksPerPeriod);
        }

        *outSampleTime = Float64(period) * kZeroTimeStampPeriod;
        *outHostTime = anchor + UInt64(Float64(period) * ticksPerPeriod);
        *outSeed = 1;
    }

    // Real-time safe, lock-free (single writer: the HAL mixes all feed clients).
    void Write(Float64 sampleTime, const Float32* src, UInt32 frames)
    {
        const SInt64 t0 = SInt64(std::llround(sampleTime));
        for (UInt32 i = 0; i < frames; i++) {
            const SInt64 t = t0 + i;
            const UInt32 idx = UInt32(t) & kRingMask;
            // seqlock-style: invalidate, write, publish.
            tags_[idx].store(kInvalidTag, std::memory_order_relaxed);
            std::atomic_thread_fence(std::memory_order_release);
            samples_[idx].store(src[i], std::memory_order_relaxed);
            tags_[idx].store(t, std::memory_order_release);
        }
    }

    // Real-time safe, lock-free, any number of readers. Never modifies the ring.
    void Read(Float64 sampleTime, Float32* dst, UInt32 frames) const
    {
        const SInt64 t0 = SInt64(std::llround(sampleTime));
        for (UInt32 i = 0; i < frames; i++) {
            const SInt64 t = t0 + i;
            const UInt32 idx = UInt32(t) & kRingMask;
            const SInt64 before = tags_[idx].load(std::memory_order_acquire);
            const Float32 v = samples_[idx].load(std::memory_order_relaxed);
            std::atomic_thread_fence(std::memory_order_acquire);
            const SInt64 after = tags_[idx].load(std::memory_order_relaxed);
            dst[i] = (t >= 0 && before == t && after == t) ? v : 0.0f;
        }
    }

private:
    void ClearRing()
    {
        for (UInt32 i = 0; i < kRingFrames; i++) {
            samples_[i].store(0.0f, std::memory_order_relaxed);
            tags_[i].store(kInvalidTag, std::memory_order_relaxed);
        }
        std::atomic_thread_fence(std::memory_order_seq_cst);
    }

    std::unique_ptr<std::atomic<Float32>[]> samples_;
    std::unique_ptr<std::atomic<SInt64>[]> tags_;

    std::mutex mutex_;
    int running_ = 0;
    std::atomic<UInt64> anchorHostTime_ {0};
    Float64 hostTicksPerFrame_ = 0;
};

// aspl::Device that takes its clock from SharedLoop.
class SourdineDevice : public aspl::Device
{
public:
    SourdineDevice(std::shared_ptr<const aspl::Context> context,
        const aspl::DeviceParameters& params,
        std::shared_ptr<SharedLoop> loop)
        : aspl::Device(std::move(context), params)
        , loop_(std::move(loop))
    {
    }

protected:
    OSStatus StartIOImpl(UInt32 clientID, UInt32 startCount) override
    {
        OSStatus status = aspl::Device::StartIOImpl(clientID, startCount);
        if (status == kAudioHardwareNoError && startCount == 0) {
            loop_->Start();
        }
        return status;
    }

    OSStatus StopIOImpl(UInt32 clientID, UInt32 startCount) override
    {
        OSStatus status = aspl::Device::StopIOImpl(clientID, startCount);
        if (startCount == 0) {
            loop_->Stop();
        }
        return status;
    }

    OSStatus GetZeroTimeStampImpl(UInt32 clientID,
        Float64* outSampleTime,
        UInt64* outHostTime,
        UInt64* outSeed) override
    {
        loop_->GetZeroTimeStamp(outSampleTime, outHostTime, outSeed);
        return kAudioHardwareNoError;
    }

private:
    std::shared_ptr<SharedLoop> loop_;
};

// Feed side: takes the HAL's mix and stores it in the ring.
class FeedHandler : public aspl::IORequestHandler
{
public:
    explicit FeedHandler(std::shared_ptr<SharedLoop> loop)
        : loop_(std::move(loop))
    {
    }

    void OnWriteMixedOutput(const std::shared_ptr<aspl::Stream>& stream,
        Float64 zeroTimestamp,
        Float64 timestamp,
        const void* bytes,
        UInt32 bytesCount) override
    {
        loop_->Write(timestamp,
            static_cast<const Float32*>(bytes),
            bytesCount / (sizeof(Float32) * kChannels));
    }

private:
    std::shared_ptr<SharedLoop> loop_;
};

// Mic side: every client reads the ring at its own sample time.
class MicHandler : public aspl::IORequestHandler
{
public:
    explicit MicHandler(std::shared_ptr<SharedLoop> loop)
        : loop_(std::move(loop))
    {
    }

    void OnReadClientInput(const std::shared_ptr<aspl::Client>& client,
        const std::shared_ptr<aspl::Stream>& stream,
        Float64 zeroTimestamp,
        Float64 timestamp,
        void* bytes,
        UInt32 bytesCount) override
    {
        loop_->Read(timestamp,
            static_cast<Float32*>(bytes),
            bytesCount / (sizeof(Float32) * kChannels));
    }

private:
    std::shared_ptr<SharedLoop> loop_;
};

aspl::StreamParameters MakeStreamParams(aspl::Direction dir)
{
    aspl::StreamParameters p;
    p.Direction = dir;
    p.StartingChannel = 1;
    p.Format.mSampleRate = kSampleRate;
    p.Format.mFormatID = kAudioFormatLinearPCM;
    p.Format.mFormatFlags =
        kAudioFormatFlagIsFloat | kAudioFormatFlagsNativeEndian | kAudioFormatFlagIsPacked;
    p.Format.mBitsPerChannel = 32;
    p.Format.mChannelsPerFrame = kChannels;
    p.Format.mBytesPerFrame = sizeof(Float32) * kChannels;
    p.Format.mFramesPerPacket = 1;
    p.Format.mBytesPerPacket = p.Format.mBytesPerFrame;
    return p;
}

aspl::DeviceParameters MakeDeviceParams()
{
    aspl::DeviceParameters p;
    p.Manufacturer = "Sourdine";
    p.SampleRate = kSampleRate;
    p.ChannelCount = kChannels;
    p.ZeroTimeStampPeriod = kZeroTimeStampPeriod;
    p.ClockDomain = kClockDomain;
    p.ClockIsStable = true;
    p.EnableMixing = true;
    return p;
}

std::shared_ptr<aspl::Driver> CreateDriver()
{
    auto tracer = std::make_shared<aspl::Tracer>(aspl::Tracer::Mode::Noop);
    auto context = std::make_shared<aspl::Context>(tracer);
    auto loop = std::make_shared<SharedLoop>();

    // Visible microphone.
    auto micParams = MakeDeviceParams();
    micParams.Name = "Sourdine";
    micParams.DeviceUID = "io.sourdine.mic";
    micParams.ModelUID = "io.sourdine.mic.model";
    micParams.CanBeDefault = true;
    micParams.CanBeDefaultForSystemSounds = false;
    auto mic = std::make_shared<SourdineDevice>(context, micParams, loop);
    mic->AddStreamAsync(MakeStreamParams(aspl::Direction::Input));
    mic->SetIOHandler(std::make_shared<MicHandler>(loop));

    // Hidden feed, written by the Sourdine app.
    auto feedParams = MakeDeviceParams();
    feedParams.Name = "Sourdine Feed";
    feedParams.DeviceUID = "io.sourdine.feed";
    feedParams.ModelUID = "io.sourdine.feed.model";
    feedParams.CanBeDefault = false;
    feedParams.CanBeDefaultForSystemSounds = false;
    auto feed = std::make_shared<SourdineDevice>(context, feedParams, loop);
    feed->AddStreamAsync(MakeStreamParams(aspl::Direction::Output));
    feed->SetIOHandler(std::make_shared<FeedHandler>(loop));
    feed->SetIsHidden(true);

    aspl::PluginParameters pluginParams;
    pluginParams.Manufacturer = "Sourdine";
    auto plugin = std::make_shared<aspl::Plugin>(context, pluginParams);
    plugin->AddDevice(mic);
    plugin->AddDevice(feed);

    return std::make_shared<aspl::Driver>(context, plugin);
}

} // namespace

extern "C" __attribute__((visibility("default"))) void* SourdineDriverEntryPoint(
    CFAllocatorRef allocator,
    CFUUIDRef typeUUID)
{
    if (!CFEqual(typeUUID, kAudioServerPlugInTypeUUID)) {
        return nullptr;
    }

    static std::shared_ptr<aspl::Driver> driver = CreateDriver();

    return driver->GetReference();
}
