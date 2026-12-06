/*
 * shim.h: C layer between Go and libopus, which is loaded with dlopen.
 *
 * libopus is not linked at build time: the firmware does not have it, we bring our own
 * bundle to the station (/data/cheshire/lib) and resolve the symbols with dlsym at Open, so
 * the opus.h headers are not needed; what we use is declared here (the ctl values
 * are ABI-stable since libopus 1.0). Go cannot call a C function pointer
 * directly, so every symbol sits behind a cho_* trampoline. The cho_ prefix
 * is required: shim.c is compiled into one binary with the alsa, yevil
 * and tflite shims, and equal external names would clash at link time.
 *
 * Built only for the station (cgo && linux && arm, see shim.c).
 */

#ifndef CHESHIRE_OPUS_SHIM_H
#define CHESHIRE_OPUS_SHIM_H

#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>

/* ---- opaque handles ---- */
typedef struct OpusEncoder OpusEncoder;
typedef struct OpusDecoder OpusDecoder;

/* Loaded library: dlopen handle and symbol table (shim.c). */
struct opus_lib;

/* dlopen + dlsym of every symbol; NULL means the reason is in err. */
struct opus_lib *cho_open(const char *path, char *err, int errlen);
void cho_close(struct opus_lib *l);

/* ---- encoder ---- */
OpusEncoder *cho_enc_create(struct opus_lib *l, int32_t fs, int ch, int app, int *err);
void cho_enc_destroy(struct opus_lib *l, OpusEncoder *e);
int32_t cho_encode(struct opus_lib *l, OpusEncoder *e, const int16_t *pcm, int frame, unsigned char *data, int32_t max);
/* opus_encoder_ctl is variadic and cannot be called from cgo, so there is
 * a fixed wrapper with one int argument for each request. */
int cho_set_bitrate(struct opus_lib *l, OpusEncoder *e, int v);
int cho_set_complexity(struct opus_lib *l, OpusEncoder *e, int v);
int cho_set_signal(struct opus_lib *l, OpusEncoder *e, int v);

/* ---- decoder ---- */
OpusDecoder *cho_dec_create(struct opus_lib *l, int32_t fs, int ch, int *err);
void cho_dec_destroy(struct opus_lib *l, OpusDecoder *d);
/* opus_decode with decode_fec=0: FEC is not used. */
int cho_decode(struct opus_lib *l, OpusDecoder *d, const unsigned char *data, int32_t len, int16_t *pcm, int frame);

/* ---- packet parsing without an instance ---- */
int cho_pkt_samples(struct opus_lib *l, const unsigned char *p, int32_t len, int32_t fs);
int cho_pkt_frames(struct opus_lib *l, const unsigned char *p, int32_t len);

#endif
