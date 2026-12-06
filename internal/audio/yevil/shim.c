//go:build cgo && linux && arm

// Loader of libyandex_evil.so and the trampolines (declarations and meaning in shim.h).
// Same build tag as the Go *_cgo.go files: otherwise on a dev machine with cgo
// go build would compile this file, and a build without cgo would refuse
// a package with C sources.

#include "shim.h"

#include <dlfcn.h>
#include <stdio.h>

// ---- signatures (verified on-device, docs/hardware.md) ----
typedef const char *(*t_vqe_err_msg)(const YandexVqeC_Error *);
typedef void (*t_vqe_err_free)(YandexVqeC_Error *);
typedef YandexVqeC_Error *(*t_cfg_from_preset)(const char *, YandexVqeC_Config **);
typedef int (*t_cfg_int)(const YandexVqeC_Config *);
typedef YandexVqeC_Error *(*t_cfg_out_cnt)(const YandexVqeC_Config *, int, int *);
typedef void (*t_cfg_free)(YandexVqeC_Config *);
typedef YandexVqeC_Error *(*t_vqe_create)(const YandexVqeC_Config *, const char *, size_t, const void *, YandexVqeC **);
typedef void (*t_vqe_free)(YandexVqeC *);
typedef YandexVqeC_Error *(*t_vqe_process)(YandexVqeC *, const float *, size_t, const float *, size_t);
typedef YandexVqeC_Error *(*t_vqe_out_data)(YandexVqeC *, int, int, const float **, size_t *);
typedef int (*t_vqe_mic_health)(YandexVqeC *, const float **, int *);
typedef int (*t_vqe_float_value)(YandexVqeC *, float *);
typedef int (*t_vqe_int_value)(YandexVqeC *, int *);
typedef YandexVqeC_Error *(*t_vqe_comm_mode)(YandexVqeC *, int);

typedef const char *(*t_sp_msg)(const spotter_error *);
typedef const char *(*t_sp_func)(const spotter_error *);
typedef int (*t_sp_type)(const spotter_error *);
typedef void (*t_sp_err_free)(spotter_error *);
typedef spotter_conf *(*t_sp_conf_read)(const char *, spotter_error **);
typedef void (*t_sp_conf_free)(spotter_conf *, spotter_error **);
typedef int (*t_sp_conf_rate)(const spotter_conf *, spotter_error **);
typedef spotter_multi_conf *(*t_mc_create)(const char *, int, spotter_error **);
typedef int (*t_mc_attach)(spotter_multi_conf *, spotter_conf *, spotter_error **);
typedef void (*t_mc_free)(spotter_multi_conf *);
typedef spotter *(*t_sp_create)(spotter_multi_conf *, unsigned, int, const int *, int, int, spotter_error **);
typedef void (*t_sp_destroy)(spotter *, spotter_error **);
typedef int (*t_sp_submit)(spotter *, const short *, int, spotter_error **);
typedef int (*t_sp_next_event)(spotter *, spotter_error **);
// spotter_get_current_phrase_id: ID of the recognised phrase (words.txt
// of the command model), the vendor voice remote.
typedef int (*t_sp_phrase_id)(spotter *, spotter_error **);
// spotter_get_local_counteractivation_score(spotter*, model, mm_proto, mm_len, err)
typedef float (*t_sp_ca_score)(spotter *, const char *, const char *, size_t, spotter_error **);
typedef int (*t_mc_ca_count)(spotter_multi_conf *, spotter_error **);
typedef const char *(*t_mc_ca_name)(spotter_multi_conf *, int, spotter_error **);
typedef const char *(*t_ev_name)(int);
typedef int (*t_is_hit)(int);

struct yevil_fn {
	t_vqe_err_msg vqe_err_msg;
	t_vqe_err_free vqe_err_free;
	t_cfg_from_preset cfg_from_preset;
	t_cfg_int cfg_chunk;
	t_cfg_int cfg_in_rate;
	t_cfg_int cfg_out_rate;
	t_cfg_int cfg_mics;
	t_cfg_int cfg_spk;
	t_cfg_int cfg_frame;
	t_cfg_out_cnt cfg_out_cnt;
	t_cfg_free cfg_free;
	t_vqe_create vqe_create;
	t_vqe_free vqe_free;
	t_vqe_process vqe_process;
	t_vqe_out_data vqe_out_data;
	t_vqe_mic_health vqe_mic_health;
	t_vqe_float_value vqe_doa;
	t_vqe_int_value vqe_active_zone;
	t_vqe_comm_mode vqe_comm_mode; // optional: communication mode (call noise suppressor)
	t_sp_msg sp_msg;
	t_sp_func sp_func;
	t_sp_type sp_type;
	t_sp_err_free sp_err_free;
	t_sp_conf_read sp_conf_read;
	t_sp_conf_free sp_conf_free;
	t_sp_conf_rate sp_conf_rate;
	t_mc_create mc_create;
	t_mc_attach mc_attach;
	t_mc_free mc_free;
	t_sp_create sp_create;
	t_sp_destroy sp_destroy;
	t_sp_submit sp_submit;
	t_sp_next_event sp_next_event;
	t_sp_phrase_id sp_phrase_id; // optional: missing in old builds
	t_sp_ca_score sp_ca_score;   // optional: counter-activation
	t_mc_ca_count mc_ca_count;   // optional
	t_mc_ca_name mc_ca_name;     // optional
	t_ev_name ev_name;
	t_is_hit is_hit;
};

struct yevil {
	void *h;            // dlopen handle
	struct yevil_fn t;  // resolved symbols
};

static int resolve(struct yevil_fn *t, void *h, char *err, int errlen) {
#define SYM(f, name) do { \
		*(void **)(&t->f) = dlsym(h, name); \
		if (!t->f) { snprintf(err, errlen, "missing symbol %s", name); return -1; } \
	} while (0)
	SYM(vqe_err_msg, "YandexVqeC_Error_GetMessage");
	SYM(vqe_err_free, "YandexVqeC_Error_Free");
	SYM(cfg_from_preset, "YandexVqeC_Config_CreateFromPreset");
	SYM(cfg_chunk, "YandexVqeC_Config_GetInputChunkSize");
	SYM(cfg_in_rate, "YandexVqeC_Config_GetInputSamplingRate");
	SYM(cfg_out_rate, "YandexVqeC_Config_GetOutputSamplingRate");
	SYM(cfg_mics, "YandexVqeC_Config_GetMicsCount");
	SYM(cfg_spk, "YandexVqeC_Config_GetSpeakersCount");
	SYM(cfg_frame, "YandexVqeC_Config_GetProcessingFrame");
	SYM(cfg_out_cnt, "YandexVqeC_Config_GetOutputChannelCount");
	SYM(cfg_free, "YandexVqeC_Config_Free");
	SYM(vqe_create, "YandexVqeC_Create");
	SYM(vqe_free, "YandexVqeC_Free");
	SYM(vqe_process, "YandexVqeC_Process");
	SYM(vqe_out_data, "YandexVqeC_GetOutputChannelData");
	// Diagnostics are not in every build: a missing symbol disables only
	// the matching telemetry, not the main audio path.
	*(void **)(&t->vqe_mic_health) = dlsym(h, "YandexVqeC_GetMicHealthConfidences");
	*(void **)(&t->vqe_doa) = dlsym(h, "YandexVqeC_GetDoa");
	*(void **)(&t->vqe_active_zone) = dlsym(h, "YandexVqeC_GetCurrentActiveZone");
	*(void **)(&t->vqe_comm_mode) = dlsym(h, "YandexVqeC_SetCommunicationMode");
	SYM(sp_msg, "spotter_error_get_message");
	SYM(sp_func, "spotter_error_get_func_name");
	SYM(sp_type, "spotter_error_get_type");
	SYM(sp_err_free, "spotter_error_free");
	SYM(sp_conf_read, "spotter_conf_read");
	SYM(sp_conf_free, "spotter_conf_free");
	SYM(sp_conf_rate, "spotter_conf_native_sample_rate");
	SYM(mc_create, "spotter_multi_conf_create");
	SYM(mc_attach, "spotter_multi_conf_attach_spotter_conf");
	SYM(mc_free, "spotter_multi_conf_free");
	SYM(sp_create, "spotter_create_from_multi_conf");
	SYM(sp_destroy, "spotter_destroy");
	SYM(sp_submit, "spotter_submit_raw_data");
	SYM(sp_next_event, "spotter_get_next_event");
	// optional: missing in old library builds, NULL is not fatal
	*(void **)(&t->sp_phrase_id) = dlsym(h, "spotter_get_current_phrase_id");
	*(void **)(&t->sp_ca_score) = dlsym(h, "spotter_get_local_counteractivation_score");
	*(void **)(&t->mc_ca_count) = dlsym(h, "spotter_multi_conf_get_local_counteractivation_models_count");
	*(void **)(&t->mc_ca_name) = dlsym(h, "spotter_multi_conf_get_local_counteractivation_model_name_by_idx");
	SYM(ev_name, "event_id_to_str");
	SYM(is_hit, "is_hit_or_subhit_event");
#undef SYM
	return 0;
}

struct yevil *chy_open(const char *path, char *err, int errlen) {
	void *h = dlopen(path, RTLD_NOW | RTLD_LOCAL);
	if (!h) {
		snprintf(err, errlen, "dlopen: %s", dlerror());
		return NULL;
	}
	struct yevil *y = (struct yevil *)calloc(1, sizeof(*y));
	if (!y) {
		snprintf(err, errlen, "calloc");
		dlclose(h);
		return NULL;
	}
	y->h = h;
	if (resolve(&y->t, h, err, errlen) != 0) {
		free(y);
		dlclose(h);
		return NULL;
	}
	return y;
}

void chy_close(struct yevil *y) {
	if (!y) return;
	dlclose(y->h);
	free(y);
}

// ---- trampolines ----
const char *chy_vqe_err_msg(struct yevil *y, const YandexVqeC_Error *e) { return y->t.vqe_err_msg(e); }
void chy_vqe_err_free(struct yevil *y, YandexVqeC_Error *e) { y->t.vqe_err_free(e); }
YandexVqeC_Error *chy_cfg_from_preset(struct yevil *y, const char *p, YandexVqeC_Config **out) { return y->t.cfg_from_preset(p, out); }
int chy_cfg_chunk(struct yevil *y, const YandexVqeC_Config *c) { return y->t.cfg_chunk(c); }
int chy_cfg_in_rate(struct yevil *y, const YandexVqeC_Config *c) { return y->t.cfg_in_rate(c); }
int chy_cfg_out_rate(struct yevil *y, const YandexVqeC_Config *c) { return y->t.cfg_out_rate(c); }
int chy_cfg_mics(struct yevil *y, const YandexVqeC_Config *c) { return y->t.cfg_mics(c); }
int chy_cfg_spk(struct yevil *y, const YandexVqeC_Config *c) { return y->t.cfg_spk(c); }
int chy_cfg_frame(struct yevil *y, const YandexVqeC_Config *c) { return y->t.cfg_frame(c); }
YandexVqeC_Error *chy_cfg_out_cnt(struct yevil *y, const YandexVqeC_Config *c, int t, int *out) { return y->t.cfg_out_cnt(c, t, out); }
void chy_cfg_free(struct yevil *y, YandexVqeC_Config *c) { y->t.cfg_free(c); }
YandexVqeC_Error *chy_vqe_create(struct yevil *y, const YandexVqeC_Config *c, const char *dir, YandexVqeC **out) { return y->t.vqe_create(c, dir, 0, NULL, out); }
void chy_vqe_free(struct yevil *y, YandexVqeC *v) { y->t.vqe_free(v); }
YandexVqeC_Error *chy_vqe_process(struct yevil *y, YandexVqeC *v, const float *mics, size_t nm, const float *spk, size_t ns) { return y->t.vqe_process(v, mics, nm, spk, ns); }
YandexVqeC_Error *chy_vqe_out_data(struct yevil *y, YandexVqeC *v, int t, int i, const float **data, size_t *n) { return y->t.vqe_out_data(v, t, i, data, n); }
int chy_has_mic_health(struct yevil *y) { return y->t.vqe_mic_health != NULL; }
int chy_has_doa(struct yevil *y) { return y->t.vqe_doa != NULL; }
int chy_has_active_zone(struct yevil *y) { return y->t.vqe_active_zone != NULL; }
int chy_vqe_mic_health(struct yevil *y, YandexVqeC *v, const float **data, int *n) { return y->t.vqe_mic_health(v, data, n); }
int chy_vqe_doa(struct yevil *y, YandexVqeC *v, float *out) { return y->t.vqe_doa(v, out); }
int chy_vqe_active_zone(struct yevil *y, YandexVqeC *v, int *out) { return y->t.vqe_active_zone(v, out); }
int chy_has_comm_mode(struct yevil *y) { return y->t.vqe_comm_mode != NULL; }
YandexVqeC_Error *chy_vqe_comm_mode(struct yevil *y, YandexVqeC *v, int mode) { return y->t.vqe_comm_mode(v, mode); }
const char *chy_sp_msg(struct yevil *y, const spotter_error *e) { return y->t.sp_msg(e); }
const char *chy_sp_func(struct yevil *y, const spotter_error *e) { return y->t.sp_func(e); }
int chy_sp_type(struct yevil *y, const spotter_error *e) { return y->t.sp_type(e); }
void chy_sp_err_free(struct yevil *y, spotter_error *e) { y->t.sp_err_free(e); }
spotter_conf *chy_sp_conf_read(struct yevil *y, const char *dir, spotter_error **err) { return y->t.sp_conf_read(dir, err); }
void chy_sp_conf_free(struct yevil *y, spotter_conf *c, spotter_error **err) { y->t.sp_conf_free(c, err); }
int chy_sp_conf_rate(struct yevil *y, const spotter_conf *c, spotter_error **err) { return y->t.sp_conf_rate(c, err); }
spotter_multi_conf *chy_mc_create(struct yevil *y, const char *s, int use, spotter_error **err) { return y->t.mc_create(s, use, err); }
int chy_mc_attach(struct yevil *y, spotter_multi_conf *mc, spotter_conf *c, spotter_error **err) { return y->t.mc_attach(mc, c, err); }
void chy_mc_free(struct yevil *y, spotter_multi_conf *mc) { y->t.mc_free(mc); }
spotter *chy_sp_create(struct yevil *y, spotter_multi_conf *mc, unsigned rate, int n, const int *ch, int a, int b, spotter_error **err) { return y->t.sp_create(mc, rate, n, ch, a, b, err); }
void chy_sp_destroy(struct yevil *y, spotter *s, spotter_error **err) { y->t.sp_destroy(s, err); }
int chy_sp_submit(struct yevil *y, spotter *s, const short *pcm, int nbytes, spotter_error **err) { return y->t.sp_submit(s, pcm, nbytes, err); }
int chy_sp_next_event(struct yevil *y, spotter *s, spotter_error **err) { return y->t.sp_next_event(s, err); }
int chy_has_phrase_id(struct yevil *y) { return y->t.sp_phrase_id != NULL; }
int chy_sp_phrase_id(struct yevil *y, spotter *s, spotter_error **err) { return y->t.sp_phrase_id ? y->t.sp_phrase_id(s, err) : -1; }
int chy_has_ca_score(struct yevil *y) { return y->t.sp_ca_score != NULL; }
float chy_sp_ca_score(struct yevil *y, spotter *s, const char *model, spotter_error **err) { return y->t.sp_ca_score(s, model, NULL, 0, err); }
int chy_has_ca_models(struct yevil *y) { return y->t.mc_ca_count != NULL && y->t.mc_ca_name != NULL; }
int chy_mc_ca_count(struct yevil *y, spotter_multi_conf *mc, spotter_error **err) { return y->t.mc_ca_count(mc, err); }
const char *chy_mc_ca_name(struct yevil *y, spotter_multi_conf *mc, int idx, spotter_error **err) { return y->t.mc_ca_name(mc, idx, err); }
const char *chy_ev_name(struct yevil *y, int ev) { return y->t.ev_name(ev); }
int chy_is_hit(struct yevil *y, int ev) { return y->t.is_hit(ev); }

void *chy_preload(const char *path) { return dlopen(path, RTLD_NOW | RTLD_LOCAL); }
