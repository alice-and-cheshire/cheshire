//go:build cgo && linux && arm

// Loader of libopus and the trampolines (declarations and meaning in shim.h).
// Same build tag as the Go *_cgo.go files: otherwise on a dev machine with cgo
// go build would compile this file, and a build without cgo would refuse
// a package with C sources.

#include "shim.h"

#include <dlfcn.h>
#include <stdio.h>

/* ctl requests (opus_defines.h). */
#define CHO_SET_BITRATE_REQUEST 4002
#define CHO_SET_COMPLEXITY_REQUEST 4010
#define CHO_SET_SIGNAL_REQUEST 4024

/* signatures (opus.h) */
typedef OpusEncoder *(*t_enc_create)(int32_t, int, int, int *);
typedef void (*t_enc_destroy)(OpusEncoder *);
typedef int32_t (*t_encode)(OpusEncoder *, const int16_t *, int, unsigned char *, int32_t);
typedef int (*t_enc_ctl)(OpusEncoder *, int, ...); // variadic
typedef OpusDecoder *(*t_dec_create)(int32_t, int, int *);
typedef void (*t_dec_destroy)(OpusDecoder *);
typedef int (*t_decode)(OpusDecoder *, const unsigned char *, int32_t, int16_t *, int, int);
typedef int (*t_pkt_samples)(const unsigned char *, int32_t, int32_t);
typedef int (*t_pkt_frames)(const unsigned char *, int32_t);

struct opus_fn {
	t_enc_create enc_create;
	t_enc_destroy enc_destroy;
	t_encode encode;
	t_enc_ctl enc_ctl;
	t_dec_create dec_create;
	t_dec_destroy dec_destroy;
	t_decode decode;
	t_pkt_samples pkt_samples;
	t_pkt_frames pkt_frames;
};

struct opus_lib {
	void *h;          // dlopen handle
	struct opus_fn t; // resolved symbols
};

static int resolve(struct opus_fn *t, void *h, char *err, int errlen) {
#define SYM(f, name) do { \
		*(void **)(&t->f) = dlsym(h, name); \
		if (!t->f) { snprintf(err, errlen, "missing symbol %s", name); return -1; } \
	} while (0)
	SYM(enc_create, "opus_encoder_create");
	SYM(enc_destroy, "opus_encoder_destroy");
	SYM(encode, "opus_encode");
	SYM(enc_ctl, "opus_encoder_ctl");
	SYM(dec_create, "opus_decoder_create");
	SYM(dec_destroy, "opus_decoder_destroy");
	SYM(decode, "opus_decode");
	SYM(pkt_samples, "opus_packet_get_nb_samples");
	SYM(pkt_frames, "opus_packet_get_nb_frames");
#undef SYM
	return 0;
}

struct opus_lib *cho_open(const char *path, char *err, int errlen) {
	void *h = dlopen(path, RTLD_NOW | RTLD_LOCAL);
	if (!h) {
		snprintf(err, errlen, "dlopen: %s", dlerror());
		return NULL;
	}
	struct opus_lib *l = (struct opus_lib *)calloc(1, sizeof(*l));
	if (!l) {
		snprintf(err, errlen, "calloc");
		dlclose(h);
		return NULL;
	}
	l->h = h;
	if (resolve(&l->t, h, err, errlen) != 0) {
		free(l);
		dlclose(h);
		return NULL;
	}
	return l;
}

void cho_close(struct opus_lib *l) {
	if (!l) return;
	dlclose(l->h);
	free(l);
}

OpusEncoder *cho_enc_create(struct opus_lib *l, int32_t fs, int ch, int app, int *err) { return l->t.enc_create(fs, ch, app, err); }
void cho_enc_destroy(struct opus_lib *l, OpusEncoder *e) { l->t.enc_destroy(e); }
int32_t cho_encode(struct opus_lib *l, OpusEncoder *e, const int16_t *pcm, int frame, unsigned char *data, int32_t max) { return l->t.encode(e, pcm, frame, data, max); }
int cho_set_bitrate(struct opus_lib *l, OpusEncoder *e, int v) { return l->t.enc_ctl(e, CHO_SET_BITRATE_REQUEST, v); }
int cho_set_complexity(struct opus_lib *l, OpusEncoder *e, int v) { return l->t.enc_ctl(e, CHO_SET_COMPLEXITY_REQUEST, v); }
int cho_set_signal(struct opus_lib *l, OpusEncoder *e, int v) { return l->t.enc_ctl(e, CHO_SET_SIGNAL_REQUEST, v); }

OpusDecoder *cho_dec_create(struct opus_lib *l, int32_t fs, int ch, int *err) { return l->t.dec_create(fs, ch, err); }
void cho_dec_destroy(struct opus_lib *l, OpusDecoder *d) { l->t.dec_destroy(d); }
int cho_decode(struct opus_lib *l, OpusDecoder *d, const unsigned char *data, int32_t len, int16_t *pcm, int frame) { return l->t.decode(d, data, len, pcm, frame, 0); }

int cho_pkt_samples(struct opus_lib *l, const unsigned char *p, int32_t len, int32_t fs) { return l->t.pkt_samples(p, len, fs); }
int cho_pkt_frames(struct opus_lib *l, const unsigned char *p, int32_t len) { return l->t.pkt_frames(p, len); }
