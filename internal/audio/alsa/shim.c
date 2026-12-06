//go:build cgo && linux && arm

// Loader of libasound and the trampolines (declarations and meaning in shim.h).
// Same build tag as the Go *_cgo.go files: otherwise on a dev machine with cgo
// go build would compile this file, and a build without cgo would refuse
// a package with C sources.

#include "shim.h"

#include <dlfcn.h>
#include <stdio.h>

typedef int (*t_pcm_open)(snd_pcm_t **, const char *, int, int);
typedef int (*t_pcm_close)(snd_pcm_t *);
typedef int (*t_pcm_drop)(snd_pcm_t *);
typedef int (*t_hw_malloc)(snd_pcm_hw_params_t **);
typedef void (*t_hw_free)(snd_pcm_hw_params_t *);
typedef int (*t_hw_any)(snd_pcm_t *, snd_pcm_hw_params_t *);
typedef int (*t_hw_set_access)(snd_pcm_t *, snd_pcm_hw_params_t *, int);
typedef int (*t_hw_set_format)(snd_pcm_t *, snd_pcm_hw_params_t *, int);
typedef int (*t_hw_set_channels)(snd_pcm_t *, snd_pcm_hw_params_t *, unsigned int);
typedef int (*t_hw_set_rate_near)(snd_pcm_t *, snd_pcm_hw_params_t *, unsigned int *, int *);
typedef int (*t_hw_set_period_near)(snd_pcm_t *, snd_pcm_hw_params_t *, snd_pcm_uframes_t *, int *);
typedef int (*t_hw_set_buffer_near)(snd_pcm_t *, snd_pcm_hw_params_t *, snd_pcm_uframes_t *);
typedef int (*t_hw_params)(snd_pcm_t *, snd_pcm_hw_params_t *);
typedef snd_pcm_sframes_t (*t_pcm_readi)(snd_pcm_t *, void *, snd_pcm_uframes_t);
typedef snd_pcm_sframes_t (*t_pcm_writei)(snd_pcm_t *, const void *, snd_pcm_uframes_t);
typedef int (*t_pcm_recover)(snd_pcm_t *, int, int);
typedef int (*t_pcm_get_params)(snd_pcm_t *, snd_pcm_uframes_t *, snd_pcm_uframes_t *);
typedef const char *(*t_strerror)(int);
typedef void (*t_config_free_global)(void);

struct alsa_fn {
	t_pcm_open pcm_open;
	t_pcm_close pcm_close;
	t_pcm_drop pcm_drop;
	t_hw_malloc hw_malloc;
	t_hw_free hw_free;
	t_hw_any hw_any;
	t_hw_set_access hw_set_access;
	t_hw_set_format hw_set_format;
	t_hw_set_channels hw_set_channels;
	t_hw_set_rate_near hw_set_rate_near;
	t_hw_set_period_near hw_set_period_near;
	t_hw_set_buffer_near hw_set_buffer_near;
	t_hw_params hw_params;
	t_pcm_readi pcm_readi;
	t_pcm_writei pcm_writei;
	t_pcm_recover pcm_recover;
	t_pcm_get_params pcm_get_params;
	t_strerror strerror;
	t_config_free_global config_free_global;
};

struct alsa_lib {
	void *h;          // dlopen handle
	struct alsa_fn t; // resolved symbols
};

static int resolve(struct alsa_fn *t, void *h, char *err, int errlen) {
#define SYM(f, name) do { \
	*(void **)(&t->f) = dlsym(h, name); \
	if (!t->f) { snprintf(err, errlen, "missing symbol %s", name); return -1; } \
	} while (0)
	SYM(pcm_open, "snd_pcm_open");
	SYM(pcm_close, "snd_pcm_close");
	SYM(pcm_drop, "snd_pcm_drop");
	SYM(hw_malloc, "snd_pcm_hw_params_malloc");
	SYM(hw_free, "snd_pcm_hw_params_free");
	SYM(hw_any, "snd_pcm_hw_params_any");
	SYM(hw_set_access, "snd_pcm_hw_params_set_access");
	SYM(hw_set_format, "snd_pcm_hw_params_set_format");
	SYM(hw_set_channels, "snd_pcm_hw_params_set_channels");
	SYM(hw_set_rate_near, "snd_pcm_hw_params_set_rate_near");
	SYM(hw_set_period_near, "snd_pcm_hw_params_set_period_size_near");
	SYM(hw_set_buffer_near, "snd_pcm_hw_params_set_buffer_size_near");
	SYM(hw_params, "snd_pcm_hw_params");
	SYM(pcm_readi, "snd_pcm_readi");
	SYM(pcm_writei, "snd_pcm_writei");
	SYM(pcm_recover, "snd_pcm_recover");
	SYM(pcm_get_params, "snd_pcm_get_params");
	SYM(strerror, "snd_strerror");
	SYM(config_free_global, "snd_config_update_free_global");
#undef SYM
	return 0;
}

struct alsa_lib *cha_open(const char *path, char *err, int errlen) {
	void *h = dlopen(path, RTLD_NOW | RTLD_LOCAL);
	if (!h) {
		snprintf(err, errlen, "dlopen: %s", dlerror());
		return NULL;
	}
	struct alsa_lib *a = (struct alsa_lib *)calloc(1, sizeof(*a));
	if (!a) {
		snprintf(err, errlen, "calloc");
		dlclose(h);
		return NULL;
	}
	a->h = h;
	if (resolve(&a->t, h, err, errlen) != 0) {
		free(a);
		dlclose(h);
		return NULL;
	}
	return a;
}

void cha_close(struct alsa_lib *a) {
	if (!a) return;
	dlclose(a->h);
	free(a);
}

int cha_pcm_open(struct alsa_lib *a, snd_pcm_t **pcm, const char *name, int stream) { return a->t.pcm_open(pcm, name, stream, 0); }
int cha_pcm_close(struct alsa_lib *a, snd_pcm_t *pcm) { return a->t.pcm_close(pcm); }
int cha_pcm_drop(struct alsa_lib *a, snd_pcm_t *pcm) { return a->t.pcm_drop(pcm); }
int cha_hw_malloc(struct alsa_lib *a, snd_pcm_hw_params_t **p) { return a->t.hw_malloc(p); }
void cha_hw_free(struct alsa_lib *a, snd_pcm_hw_params_t *p) { a->t.hw_free(p); }
int cha_hw_any(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p) { return a->t.hw_any(pcm, p); }
int cha_set_access(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p) { return a->t.hw_set_access(pcm, p, ALSA_ACCESS_RW_INTERLEAVED); }
int cha_set_format(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, int fmt) { return a->t.hw_set_format(pcm, p, fmt); }
int cha_set_channels(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, unsigned int ch) { return a->t.hw_set_channels(pcm, p, ch); }
int cha_set_rate_near(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, unsigned int *rate, int *dir) { return a->t.hw_set_rate_near(pcm, p, rate, dir); }
int cha_set_period_near(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, snd_pcm_uframes_t *period, int *dir) { return a->t.hw_set_period_near(pcm, p, period, dir); }
int cha_set_buffer_near(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p, snd_pcm_uframes_t *buf) { return a->t.hw_set_buffer_near(pcm, p, buf); }
int cha_hw_params(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_hw_params_t *p) { return a->t.hw_params(pcm, p); }
snd_pcm_sframes_t cha_pcm_readi(struct alsa_lib *a, snd_pcm_t *pcm, void *buf, snd_pcm_uframes_t n) { return a->t.pcm_readi(pcm, buf, n); }
snd_pcm_sframes_t cha_pcm_writei(struct alsa_lib *a, snd_pcm_t *pcm, const void *buf, snd_pcm_uframes_t n) { return a->t.pcm_writei(pcm, buf, n); }
int cha_pcm_recover(struct alsa_lib *a, snd_pcm_t *pcm, int err) { return a->t.pcm_recover(pcm, err, 1); }
int cha_pcm_get_params(struct alsa_lib *a, snd_pcm_t *pcm, snd_pcm_uframes_t *buf, snd_pcm_uframes_t *period) { return a->t.pcm_get_params(pcm, buf, period); }
const char *cha_strerror(struct alsa_lib *a, int err) { return a->t.strerror(err); }
void cha_config_free_global(struct alsa_lib *a) { a->t.config_free_global(); }
