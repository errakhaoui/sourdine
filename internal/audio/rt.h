// Real-time layer of the audio engine, in C so that no Go code ever runs on
// a CoreAudio real-time thread (see docs/audio.md, "Why C callbacks").
#ifndef SW_RT_H
#define SW_RT_H

#include <stdint.h>
#include <portaudio.h>

// Lock-free single-producer / single-consumer ring of mono float samples.
// w is written only by the producer, r only by the consumer.
typedef struct swring {
	uint64_t w;
	char pad1[56];
	uint64_t r;
	char pad2[56];
	uint64_t overflows;  // events where samples were dropped
	uint64_t underruns;  // events where the consumer got less than asked
	uint64_t callbacks;  // device callbacks served
	uint64_t skipReq;    // producer asks the consumer to drop this many oldest samples
	uint64_t lastRead;   // consumer: (time_us << 16) | frames read
	int64_t primeLevel;  // consumer plays silence until fill >= primeLevel
	uint32_t primed;     // consumer: 1 once primed, back to 0 after an underrun
	uint32_t peakBits;   // float bits of the last callback's peak
	int64_t lastCbUs;    // consumer callback time (us), for gap tracking
	int64_t maxGapUs;    // longest gap between two callbacks
	uint64_t mask;
	float *data;
	int nch;             // device channels (interleaved)
	int mix;             // input: 0 = channel 0, 1 = average
	void *sem;           // input ring: dispatch semaphore signalled per callback
	int64_t maxWakeUs;   // input ring: longest callback -> sw_wait return delay (C side)
	float lastD;         // consumer: last sample step
	float lastV;         // consumer: last sample written (ramped down after a dropout)
	int fadeIn;          // consumer: samples of fade-in left after a (re)start
	int64_t startRefUs;  // producer: time its start request refers to
	double perUs;        // consumer rate, samples per microsecond (start alignment)
} swring;

// skipReq flags: bit 63 = quiet (not an overflow), bit 62 = start playing
// right after the skip (the producer's controlled (re)start).
#define SW_SKIP_QUIET (1ull << 63)
#define SW_SKIP_START (1ull << 62)
#define SW_SKIP_XFADE (1ull << 61) // drop while playing: 1 ms crossfade splice
#define SW_FADE 48   // 1 ms at 48 kHz: fade around a dropout, no click

swring *sw_ring_new(int minCap, int nch, int mix, int withSem);
void sw_ring_free(swring *r);
int64_t sw_now_us(void);
int sw_ring_cap(swring *r);
int64_t sw_ring_len(swring *r);
uint64_t sw_load(uint64_t *p);
void sw_store(uint64_t *p, uint64_t v);
void sw_store_i64(int64_t *p, int64_t v);

int sw_ring_write(swring *r, const float *p, int n);     // producer
int sw_ring_read_avail(swring *r, float *p, int n);      // consumer, no counting
int sw_ring_read(swring *r, float *p, int n);            // consumer, zero-fill + underrun
int sw_ring_drop_oldest(swring *r, int n);               // consumer

// Callback bodies (also called directly by the tests).
void sw_produce(swring *r, const float *in, int frames, int64_t nowUs);              // input device -> ring
void sw_consume(swring *r, float *out, int frames, int64_t nowUs);    // ring -> output device

// Blocks until the input callback signals or ms elapse. 1 = signalled.
int sw_wait(swring *r, int ms);

// Open PortAudio streams whose callbacks are pure C (sw_produce/sw_consume).
PaError sw_open(int input, int dev, int nch, double rate, int frames, double latency,
	swring *r, PaStream **s);
PaError sw_open_nice_out(int dev, int nch, double rate, int frames, double latency, swring *r, PaStream **s);

// Makes the calling thread real-time (time-constraint policy). 1 = ok.
int sw_boost_thread(int periodUs, int computeUs);

#endif
