/*
 * shim.h: C layer between Go and the stock libtflite.so, which is loaded with
 * dlopen.
 *
 * The signatures match the public tensorflow/lite/c/c_api.h, but the header
 * itself is not needed: the firmware does not have it, and the symbols are resolved with dlsym at Open.
 * Part of the ABI is not in every stock library (tensor names, Invoke,
 * Resize, buffer copies, the vendor custom op resolver), so there are
 * cht_has_* flags and a separate cht_resolve_custom_resolver for it: old
 * libraries keep the basic API. Go cannot call a C function pointer
 * directly, so every symbol sits behind a cht_* trampoline. The
 * cht_ prefix is required: shim.c is compiled into one binary with the alsa,
 * opus and yevil shims, and equal external names would clash at link time.
 *
 * Built only for the station (cgo && linux && arm, see shim.c).
 */

#ifndef CHESHIRE_TFLITE_SHIM_H
#define CHESHIRE_TFLITE_SHIM_H

#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>

/* ---- opaque handles ---- */
typedef struct TfLiteModel TfLiteModel;
typedef struct TfLiteInterpreterOptions TfLiteInterpreterOptions;
typedef struct TfLiteInterpreter TfLiteInterpreter;
typedef struct TfLiteTensor TfLiteTensor;
typedef int TfLiteStatus;

/* Loaded library: dlopen handle and symbol table (shim.c). */
struct tflite_lib;

/* dlopen + dlsym of the basic API; NULL means the reason is in err. */
struct tflite_lib *cht_open(const char *path, char *err, int errlen);
void cht_close(struct tflite_lib *l);

/* Resolves the optional ABI of the vendor resolver; -1 means it is missing. */
int cht_resolve_custom_resolver(struct tflite_lib *l, char *err, int errlen);

/* ---- model, options, interpreter, resolver ---- */
TfLiteModel *cht_model_create_from_file(struct tflite_lib *l, const char *path);
void cht_model_delete(struct tflite_lib *l, TfLiteModel *m);
TfLiteInterpreterOptions *cht_options_create(struct tflite_lib *l);
void cht_options_delete(struct tflite_lib *l, TfLiteInterpreterOptions *o);
void cht_options_set_num_threads(struct tflite_lib *l, TfLiteInterpreterOptions *o, int32_t n);
TfLiteInterpreter *cht_interpreter_create(struct tflite_lib *l, const TfLiteModel *m, const TfLiteInterpreterOptions *o);
void cht_interpreter_delete(struct tflite_lib *l, TfLiteInterpreter *i);
TfLiteStatus cht_interpreter_allocate_tensors(struct tflite_lib *l, TfLiteInterpreter *i);
void *cht_custom_op_resolver_create(struct tflite_lib *l, const char *tag);
void cht_custom_op_resolver_delete(struct tflite_lib *l, void *r);
void cht_add_custom_ops_registrators(struct tflite_lib *l, TfLiteInterpreterOptions *o);
TfLiteInterpreter *cht_interpreter_create_with_custom_resolver(struct tflite_lib *l, const TfLiteModel *m, void *r, const TfLiteInterpreterOptions *o);
int cht_enable_xnnpack_delegate(struct tflite_lib *l, void *r);
int cht_enable_nnapi_delegate(struct tflite_lib *l, void *r);

/* ---- execution and tensors (cht_has_*: the optional symbol was found) ---- */
int cht_has_interpreter_invoke(struct tflite_lib *l);
TfLiteStatus cht_interpreter_invoke(struct tflite_lib *l, TfLiteInterpreter *i);
int cht_has_interpreter_resize_input_tensor(struct tflite_lib *l);
TfLiteStatus cht_interpreter_resize_input_tensor(struct tflite_lib *l, TfLiteInterpreter *i, int32_t index, const int32_t *dims, int32_t dims_size);
int32_t cht_get_input_tensor_count(struct tflite_lib *l, const TfLiteInterpreter *i);
int32_t cht_get_output_tensor_count(struct tflite_lib *l, const TfLiteInterpreter *i);
const TfLiteTensor *cht_get_input_tensor(struct tflite_lib *l, const TfLiteInterpreter *i, int32_t n);
const TfLiteTensor *cht_get_output_tensor(struct tflite_lib *l, const TfLiteInterpreter *i, int32_t n);
int cht_tensor_type(struct tflite_lib *l, const TfLiteTensor *t);
const char *cht_tensor_name(struct tflite_lib *l, const TfLiteTensor *t);
int32_t cht_tensor_num_dims(struct tflite_lib *l, const TfLiteTensor *t);
int32_t cht_tensor_dim(struct tflite_lib *l, const TfLiteTensor *t, int32_t n);
size_t cht_tensor_byte_size(struct tflite_lib *l, const TfLiteTensor *t);
int cht_has_tensor_copy_from_buffer(struct tflite_lib *l);
TfLiteStatus cht_tensor_copy_from_buffer(struct tflite_lib *l, TfLiteTensor *t, const void *data, size_t size);
int cht_has_tensor_copy_to_buffer(struct tflite_lib *l);
TfLiteStatus cht_tensor_copy_to_buffer(struct tflite_lib *l, const TfLiteTensor *t, void *data, size_t size);

#endif
