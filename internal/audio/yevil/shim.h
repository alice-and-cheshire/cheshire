/*
 * shim.h: C layer between Go and libyandex_evil.so, which is loaded with dlopen.
 *
 * The firmware ships no headers; the signatures come from tracing the stock
 * firmware and were checked live (package doc in yevil.go, docs/hardware.md);
 * their canonical form is the function pointers in shim.c. yandex_evil.h next
 * to it is a reference header of the same API for reading and for C probes;
 * it is not part of the package build.
 *
 * Go cannot call a C function pointer directly, so every symbol sits behind a
 * chy_* trampoline. The chy_ prefix is required: shim.c is compiled into one
 * binary with the alsa, opus and tflite shims, and equal external names would
 * clash at link time.
 *
 * Built only for the station (cgo && linux && arm, see shim.c).
 */

#ifndef CHESHIRE_YEVIL_SHIM_H
#define CHESHIRE_YEVIL_SHIM_H

#include <stddef.h>
#include <stdlib.h>

/* ---- opaque handles ---- */
typedef struct YandexVqeC_Error YandexVqeC_Error;
typedef struct YandexVqeC_Config YandexVqeC_Config;
typedef struct YandexVqeC YandexVqeC;
typedef struct spotter_error spotter_error;
typedef struct spotter_conf spotter_conf;
typedef struct spotter_multi_conf spotter_multi_conf;
typedef struct spotter spotter;

/* Loaded library: dlopen handle and symbol table (shim.c). */
struct yevil;

/* dlopen + dlsym of every required symbol; NULL means the reason is in err. */
struct yevil *chy_open(const char *path, char *err, int errlen);
void chy_close(struct yevil *y);

/* libyandex_evil.so has no DT_RUNPATH: the stock firmware resolves libtflite.so
 * through the rpath of maind. When our process calls dlopen, the dependency has
 * to be loaded by hand, by full path from the same directory; by SONAME it then
 * satisfies NEEDED. The handle is never closed on purpose: it is needed as long
 * as the library itself is loaded. */
void *chy_preload(const char *path);

/* ---- VQE: errors and configuration ---- */
const char *chy_vqe_err_msg(struct yevil *y, const YandexVqeC_Error *e);
void chy_vqe_err_free(struct yevil *y, YandexVqeC_Error *e);
YandexVqeC_Error *chy_cfg_from_preset(struct yevil *y, const char *p, YandexVqeC_Config **out);
int chy_cfg_chunk(struct yevil *y, const YandexVqeC_Config *c);
int chy_cfg_in_rate(struct yevil *y, const YandexVqeC_Config *c);
int chy_cfg_out_rate(struct yevil *y, const YandexVqeC_Config *c);
int chy_cfg_mics(struct yevil *y, const YandexVqeC_Config *c);
int chy_cfg_spk(struct yevil *y, const YandexVqeC_Config *c);
int chy_cfg_frame(struct yevil *y, const YandexVqeC_Config *c);
YandexVqeC_Error *chy_cfg_out_cnt(struct yevil *y, const YandexVqeC_Config *c, int t, int *out);
void chy_cfg_free(struct yevil *y, YandexVqeC_Config *c);

/* ---- VQE: instance ---- */
/* YandexVqeC_Create with the stock trailing arguments (0, NULL). */
YandexVqeC_Error *chy_vqe_create(struct yevil *y, const YandexVqeC_Config *c, const char *dir, YandexVqeC **out);
void chy_vqe_free(struct yevil *y, YandexVqeC *v);
YandexVqeC_Error *chy_vqe_process(struct yevil *y, YandexVqeC *v, const float *mics, size_t nm, const float *spk, size_t ns);
YandexVqeC_Error *chy_vqe_out_data(struct yevil *y, YandexVqeC *v, int t, int i, const float **data, size_t *n);

/* Diagnostics are not in every build: chy_has_* means the symbol was found. */
int chy_has_mic_health(struct yevil *y);
int chy_has_doa(struct yevil *y);
int chy_has_active_zone(struct yevil *y);
int chy_vqe_mic_health(struct yevil *y, YandexVqeC *v, const float **data, int *n);
int chy_vqe_doa(struct yevil *y, YandexVqeC *v, float *out);
int chy_vqe_active_zone(struct yevil *y, YandexVqeC *v, int *out);
/* YandexVqeC_SetCommunicationMode(vqe, mode): optional symbol. */
int chy_has_comm_mode(struct yevil *y);
YandexVqeC_Error *chy_vqe_comm_mode(struct yevil *y, YandexVqeC *v, int mode);

/* ---- spotter: errors ---- */
const char *chy_sp_msg(struct yevil *y, const spotter_error *e);
const char *chy_sp_func(struct yevil *y, const spotter_error *e);
int chy_sp_type(struct yevil *y, const spotter_error *e);
void chy_sp_err_free(struct yevil *y, spotter_error *e);

/* ---- spotter: configurations ---- */
spotter_conf *chy_sp_conf_read(struct yevil *y, const char *dir, spotter_error **err);
void chy_sp_conf_free(struct yevil *y, spotter_conf *c, spotter_error **err);
int chy_sp_conf_rate(struct yevil *y, const spotter_conf *c, spotter_error **err);
spotter_multi_conf *chy_mc_create(struct yevil *y, const char *s, int use, spotter_error **err);
int chy_mc_attach(struct yevil *y, spotter_multi_conf *mc, spotter_conf *c, spotter_error **err);
void chy_mc_free(struct yevil *y, spotter_multi_conf *mc);

/* ---- spotter: instance and events ---- */
spotter *chy_sp_create(struct yevil *y, spotter_multi_conf *mc, unsigned rate, int n, const int *ch, int a, int b, spotter_error **err);
void chy_sp_destroy(struct yevil *y, spotter *s, spotter_error **err);
/* nbytes is the PCM size in bytes (int16 × channels × samples), as in the stock firmware. */
int chy_sp_submit(struct yevil *y, spotter *s, const short *pcm, int nbytes, spotter_error **err);
int chy_sp_next_event(struct yevil *y, spotter *s, spotter_error **err);
/* spotter_get_current_phrase_id: phrase ID (words.txt of the command model),
 * the vendor voice remote. Missing in old builds: then -1. */
int chy_has_phrase_id(struct yevil *y);
int chy_sp_phrase_id(struct yevil *y, spotter *s, spotter_error **err);
/* Local counter-activation (signatures from the disassembler and live probe
 * calls, 2026-11-29). The score is a float in s0 (armhf hard-float); call it
 * right after a confirmed event; the mm features (stock protobuf) are not
 * passed: NULL, 0. Missing in the build: chy_has_ca_score == 0. */
int chy_has_ca_score(struct yevil *y);
float chy_sp_ca_score(struct yevil *y, spotter *s, const char *model, spotter_error **err);
int chy_has_ca_models(struct yevil *y);
int chy_mc_ca_count(struct yevil *y, spotter_multi_conf *mc, spotter_error **err);
const char *chy_mc_ca_name(struct yevil *y, spotter_multi_conf *mc, int idx, spotter_error **err);
const char *chy_ev_name(struct yevil *y, int ev);
int chy_is_hit(struct yevil *y, int ev);

#endif
