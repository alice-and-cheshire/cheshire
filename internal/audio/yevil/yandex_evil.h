/*
 * yandex_evil.h: our reconstruction of the C interface of libyandex_evil.so
 * (Yandex Station Midi, platform `cucumber`, firmware 0.369.1.46/.50).
 *
 * This is not a vendor header and contains no vendor code: the firmware
 * ships no headers. The declarations below were written by this project
 * from interoperability work on our own devices: the library's exported
 * symbol names (143 exports, 30 of them confirmed by tracing the stock
 * firmware and live), an LD_PRELOAD tracer and a probe run on the station
 * (2026-10-24). Parameter names and comments are ours; the event names are
 * the strings event_id_to_str returns.
 * Neither the library nor its models are in this repository: cheshire-audiod
 * loads them at run time with dlopen, on the user's own speaker
 * (docs/device-access.md).
 *
 * What was confirmed: VQE preset cucumber (3072 samples @ 96 kHz,
 * 4 microphones + 4 speakers), the «Алиса» spotter with the NPU verifier.
 * History in docs/hardware.md; the working wrapper is internal/audio/yevil
 * (Go, dlopen; the canonical signatures are the function pointers in its
 * shim.c, and this file is kept in sync with it).
 *
 * VQE channel types (indices for GetOutputChannelData) and spotter events
 * were read from a running device (cmd/yevil-check, event_id_to_str).
 * Memory ownership rules were recovered from crashes on the station:
 * multi_conf_free frees the attached spotter_conf itself; a double
 * free corrupted the heap.
 */

#ifndef YANDEX_EVIL_H
#define YANDEX_EVIL_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* ---- opaque handles ---- */

typedef struct YandexVqeC_Error   YandexVqeC_Error;
typedef struct YandexVqeC_Config  YandexVqeC_Config;
typedef struct YandexVqeC        YandexVqeC;
typedef struct spotter_error      spotter_error;
typedef struct spotter_conf      spotter_conf;
typedef struct spotter_multi_conf spotter_multi_conf;
typedef struct spotter           spotter;

/* ---- VQE: configuration ---- */

/* Config from a named preset ("cucumber"). */
YandexVqeC_Error *YandexVqeC_Config_CreateFromPreset(const char *preset,
                                                    YandexVqeC_Config **out);
int    YandexVqeC_Config_GetInputChunkSize(const YandexVqeC_Config *);   /* 3072 */
int    YandexVqeC_Config_GetInputSamplingRate(const YandexVqeC_Config *); /* 96000 */
int    YandexVqeC_Config_GetOutputSamplingRate(const YandexVqeC_Config *);/* 16000 */
int    YandexVqeC_Config_GetMicsCount(const YandexVqeC_Config *);       /* 4 */
int    YandexVqeC_Config_GetSpeakersCount(const YandexVqeC_Config *);   /* 4 */
int    YandexVqeC_Config_GetProcessingFrame(const YandexVqeC_Config *);
YandexVqeC_Error *YandexVqeC_Config_GetOutputChannelCount(const YandexVqeC_Config *,
                                                          int type, int *count);
void   YandexVqeC_Config_Free(YandexVqeC_Config *);

/* ---- VQE: processing ---- */

/* Create an instance; models_dir = "/system/vendor/quasar/vqe_models".
 * The last two arguments (size_t + const void*) are not understood;
 * the stock firmware passes 0/NULL. */
YandexVqeC_Error *YandexVqeC_Create(const YandexVqeC_Config *,
                                    const char *models_dir,
                                    size_t unknown_size,
                                    const void *unknown_ptr,
                                    YandexVqeC **out);
void   YandexVqeC_Free(YandexVqeC *);

/* One ALSA period: mics and spk are deinterleaved float, chunk samples
 * per channel (4 microphone channels + 4 reference channels). */
YandexVqeC_Error *YandexVqeC_Process(YandexVqeC *,
                                     const float *mics, size_t mics_len,
                                     const float *spk, size_t spk_len);

/* Fetch an output channel (the stock firmware converts float to int16).
 * type: see vqe_output_channel_type; count is the number of int16 values.
 * The pointer is valid until the next Process. */
YandexVqeC_Error *YandexVqeC_GetOutputChannelData(YandexVqeC *, int type,
                                                  int count,
                                                  const float **data,
                                                  size_t *out_len);

/* Diagnostics: 0 = success; for mic health the length counts floats, not bytes.
 * Signatures recovered from the ARM code of the exports, 2026-11-22. */
int YandexVqeC_GetMicHealthConfidences(YandexVqeC *, const float **data, int *count);
int YandexVqeC_GetDoa(YandexVqeC *, float *degrees);
int YandexVqeC_GetCurrentActiveZone(YandexVqeC *, int *zone);

/* ---- VQE: errors ---- */

const char *YandexVqeC_Error_GetMessage(const YandexVqeC_Error *);
void        YandexVqeC_Error_Free(YandexVqeC_Error *);

/* ---- spotter: configuration ---- */

/* Model directory, for example
 * "/system/vendor/quasar/spotter_models/activation/alisa". */
spotter_conf *spotter_conf_read(const char *dir, spotter_error **err);
void   spotter_conf_free(spotter_conf *, spotter_error **);
int    spotter_conf_native_sample_rate(const spotter_conf *, spotter_error **); /* 16000 */

/* Multi-configuration: counter-activation (preset "Yandex cucumber" in
 * quasar.cfg) + attached spotter configs. */
spotter_multi_conf *spotter_multi_conf_create(const char *preset,
                                              int enable_contraction,
                                              spotter_error **err);
int    spotter_multi_conf_attach_spotter_conf(spotter_multi_conf *,
                                              spotter_conf *, spotter_error **);
void   spotter_multi_conf_free(spotter_multi_conf *); /* frees the attached configs itself */

/* ---- spotter: instance and events ---- */

/* sample_rate = 16000; channels are indices of VQE outputs (stock cucumber:
 * {0, 3, 4}: processed_mic 1/0, 1/3 and mixed 2/0). */
spotter *spotter_create_from_multi_conf(spotter_multi_conf *,
                                         unsigned sample_rate,
                                         int channel_count,
                                         const int *channels,
                                         int unknown_a,
                                         int unknown_b,
                                         spotter_error **err);
void   spotter_destroy(spotter *, spotter_error **);

/* Feeds count int16 values of the channel mix. */
int    spotter_submit_raw_data(spotter *, const int16_t *data, int count,
                               spotter_error **err);

/* Next spotter event or 0 (not enough data). */
int    spotter_get_next_event(spotter *, spotter_error **err);

/* ---- VQE communication mode (disassembler + probe 2026-11-29) ---- */

/* 0 = no call, 1 = call (neural noise suppressor on channel 9), 2 = probably baby monitor.
 * Switch between Process calls; switching to 1 reloads model_call.nnet (~5 ms). */
YandexVqeC_Error *YandexVqeC_SetCommunicationMode(YandexVqeC *, int mode);

/* ---- local counter-activation (Ghidra + live calls, 2026-11-29) ---- */

/* MultiConf models: enable_contraction=1 gives the built-in "client_fallback";
 * the attached spotter_models/counteractivation directory of the Midi adds the tflite
 * "local-ab1-tiny-husky-53". */
int         spotter_multi_conf_get_local_counteractivation_models_count(spotter_multi_conf *, spotter_error **);
const char *spotter_multi_conf_get_local_counteractivation_model_name_by_idx(spotter_multi_conf *, int idx,
                                                                             spotter_error **);
/* Score of the last confirmed activation (float in s0). mm_features is
 * the serialised stock protobuf (probably NAlice.TCounteractivationFeatures);
 * NULL/0 are allowed. After a SUBHIT: the error «No spotter triggered…». */
float spotter_get_local_counteractivation_score(spotter *, const char *model_name,
                                                const char *mm_features, size_t mm_len,
                                                spotter_error **err);

/* ---- events (values confirmed with event_id_to_str on the station) ---- */

enum spotter_event {
	EVENT_NEED_MORE_DATA_FOR_1ST_STAGE = 0,
	EVENT_SUBHIT                      = 1,
	EVENT_CONFIRMATION_1ST_STAGE      = 2,
	EVENT_1ST_STAGE_HIT               = 3, /* Kaldi stage: «Алиса» heard */
	EVENT_NEED_MORE_DATA_FOR_2ND_STAGE = 4,
	EVENT_CONFIRMATION_2ND_STAGE      = 5, /* NPU verifier: confirmed */
	EVENT_REJECTION_2ND_STAGE          = 6, /* NPU rejected (false activation) */
	EVENT_FINISH                      = 7,
	EVENT_ACTIVATION_SEAMLESS          = 8,
	EVENT_NEED_MORE_DATA_FOR_SEAM_VAD  = 9,
};

const char *event_id_to_str(int event);
int         is_hit_or_subhit_event(int event); /* {1, 2, 5} */

/* ---- VQE output channel types (read from the device) ---- */

enum vqe_output_channel_type {
	VQE_OUT_PROCESSED_MIC = 1, /* speech + reference without AEC, channels 0..Mics-1 */
	VQE_OUT_MIXED         = 2, /* mixed channel (2/0) */
	VQE_OUT_LOOPBACK      = 4, /* pass-through reference 0..3 */
	VQE_OUT_AEC_SPEECH    = 6, /* AEC-cleaned speech (~96 ms delay) */
	VQE_OUT_OMNI_GAIN     = 9, /* omni ×50; in a call, the GTCRN noise suppressor output */
};

/* ---- spotter: errors ---- */

const char *spotter_error_get_message(const spotter_error *);
const char *spotter_error_get_func_name(const spotter_error *);
int         spotter_error_get_type(const spotter_error *);
void        spotter_error_free(spotter_error *);

#ifdef __cplusplus
}
#endif

#endif /* YANDEX_EVIL_H */
