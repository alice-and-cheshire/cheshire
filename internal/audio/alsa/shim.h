/*
 * shim.h: C layer between Go and libasound, which is loaded with dlopen.
 *
 * Neither the station firmware nor the dev machine has libasound headers, so
 * the needed types and enum values are declared here (alsa/pcm.h), and the functions
 * are resolved with dlsym at Open. Go cannot call a C function pointer
 * directly, so every symbol sits behind a cha_* trampoline. The cha_ prefix
 * is required: shim.c is compiled into one binary with the opus, yevil
 * and tflite shims, and equal external names would clash at link time.
 *
 * Built only for the station (cgo && linux && arm, see shim.c).
 */

#ifndef CHESHIRE_ALSA_SHIM_H
#define CHESHIRE_ALSA_SHIM_H

#include <stddef.h>
#include <stdlib.h>

/* ---- opaque handles ALSA ---- */
typedef struct _snd_pcm snd_pcm_t;
typedef struct _snd_pcm_hw_params snd_pcm_hw_params_t;
typedef unsigned long snd_pcm_uframes_t;
typedef long snd_pcm_sframes_t;

/* ALSA enum values (alsa/pcm.h): stream, access, format.
 * The mode of snd_pcm_open is always 0 (blocking), fixed in the trampoline. */
#define ALSA_STREAM_PLAYBACK 0
#define ALSA_STREAM_CAPTURE 1
#define ALSA_ACCESS_RW_INTERLEAVED 3
#define ALSA_FORMAT_S16_LE 2
#define ALSA_FORMAT_S32_LE 10

/* Loaded library: dlopen handle and symbol table (shim.c). */
struct alsa_lib;

/* dlopen + dlsym of every symbol; NULL means the reason is in err. */
struct alsa_lib *cha_open(const char *path, char *err, int errlen);
void cha_close(struct alsa_lib *a);

/* ---- trampolines ---- */
int cha_pcm_open(struct alsa_lib *a, snd_pcm_t **pcm, const char *name, int stream);
int cha_pcm_close(struct alsa_lib *a, snd_pcm_t *pcm);
int cha_pcm_drop(struct alsa_lib *a, snd_pcm_t *pcm);
int cha_hw_malloc(struct alsa_lib *a, snd_pcm_hw_params_t **p);
void cha_hw_free(struct alsa_lib *a, snd_pcm_hw_params_t *p);
int cha_hw_any(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p);
int cha_set_access(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p);
int cha_set_format(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, int fmt);
int cha_set_channels(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, unsigned int ch);
int cha_set_rate_near(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, unsigned int *rate, int *dir);
int cha_set_period_near(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, snd_pcm_uframes_t *period, int *dir);
int cha_set_buffer_near(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, snd_pcm_uframes_t *buf);
int cha_hw_params(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p);
snd_pcm_sframes_t cha_pcm_readi(struct alsa_lib *a, snd_pcm_t *pcm, void *buf, snd_pcm_uframes_t n);
snd_pcm_sframes_t cha_pcm_writei(struct alsa_lib *a, snd_pcm_t *pcm, const void *buf, snd_pcm_uframes_t n);
/* snd_pcm_recover with silent=1: XRUN is healed quietly, Go keeps count. */
int cha_pcm_recover(struct alsa_lib *a, snd_pcm_t *pcm, int err);
int cha_pcm_get_params(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_uframes_t *buf, snd_pcm_uframes_t *period);
const char *cha_strerror(struct alsa_lib *a, int err);
/* snd_config_update_free_global: without it every snd_pcm_open leaks memory. */
void cha_config_free_global(struct alsa_lib *a);

#endif
