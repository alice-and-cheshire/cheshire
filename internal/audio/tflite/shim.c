//go:build cgo && linux && arm

// Loader of libtflite.so and the trampolines (declarations and meaning in shim.h).
// Same build tag as the Go *_cgo.go files: otherwise on a dev machine with cgo
// go build would compile this file, and a build without cgo would refuse
// a package with C sources.

#include "shim.h"

#include <dlfcn.h>
#include <stdio.h>

// ---- signatures (tensorflow/lite/c/c_api.h) ----
typedef TfLiteModel *(*t_model_create_from_file)(const char *);
typedef void (*t_model_delete)(TfLiteModel *);
typedef TfLiteInterpreterOptions *(*t_options_create)(void);
typedef void (*t_options_delete)(TfLiteInterpreterOptions *);
typedef void (*t_options_set_num_threads)(TfLiteInterpreterOptions *, int32_t);
typedef TfLiteInterpreter *(*t_interpreter_create)(const TfLiteModel *, const TfLiteInterpreterOptions *);
typedef void (*t_interpreter_delete)(TfLiteInterpreter *);
typedef TfLiteStatus (*t_interpreter_allocate_tensors)(TfLiteInterpreter *);
typedef TfLiteStatus (*t_interpreter_invoke)(TfLiteInterpreter *);
typedef TfLiteStatus (*t_interpreter_resize_input_tensor)(TfLiteInterpreter *, int32_t, const int32_t *, int32_t);
typedef void *(*t_custom_op_resolver_create)(const char *);
typedef void (*t_custom_op_resolver_delete)(void *);
typedef void (*t_add_custom_ops_registrators)(TfLiteInterpreterOptions *);
typedef TfLiteInterpreter *(*t_interpreter_create_with_custom_resolver)(const TfLiteModel *, void *, const TfLiteInterpreterOptions *);
typedef int (*t_enable_xnnpack_delegate)(void *);
typedef int (*t_enable_nnapi_delegate)(void *);
typedef int32_t (*t_interpreter_get_input_tensor_count)(const TfLiteInterpreter *);
typedef int32_t (*t_interpreter_get_output_tensor_count)(const TfLiteInterpreter *);
typedef const TfLiteTensor *(*t_interpreter_get_input_tensor)(const TfLiteInterpreter *, int32_t);
typedef TfLiteTensor *(*t_interpreter_get_output_tensor)(const TfLiteInterpreter *, int32_t);
typedef int (*t_tensor_type)(const TfLiteTensor *);
typedef const char *(*t_tensor_name)(const TfLiteTensor *);
typedef int32_t (*t_tensor_num_dims)(const TfLiteTensor *);
typedef int32_t (*t_tensor_dim)(const TfLiteTensor *, int32_t);
typedef size_t (*t_tensor_byte_size)(const TfLiteTensor *);
typedef TfLiteStatus (*t_tensor_copy_from_buffer)(TfLiteTensor *, const void *, size_t);
typedef TfLiteStatus (*t_tensor_copy_to_buffer)(const TfLiteTensor *, void *, size_t);

struct tflite_fn {
	t_model_create_from_file model_create_from_file;
	t_model_delete model_delete;
	t_options_create options_create;
	t_options_delete options_delete;
	t_options_set_num_threads options_set_num_threads;
	t_interpreter_create interpreter_create;
	t_interpreter_delete interpreter_delete;
	t_interpreter_allocate_tensors interpreter_allocate_tensors;
	t_interpreter_invoke interpreter_invoke;
	t_interpreter_resize_input_tensor interpreter_resize_input_tensor;
	t_custom_op_resolver_create custom_op_resolver_create;
	t_custom_op_resolver_delete custom_op_resolver_delete;
	t_add_custom_ops_registrators add_custom_ops_registrators;
	t_interpreter_create_with_custom_resolver interpreter_create_with_custom_resolver;
	t_enable_xnnpack_delegate enable_xnnpack_delegate;
	t_enable_nnapi_delegate enable_nnapi_delegate;
	t_interpreter_get_input_tensor_count interpreter_get_input_tensor_count;
	t_interpreter_get_output_tensor_count interpreter_get_output_tensor_count;
	t_interpreter_get_input_tensor interpreter_get_input_tensor;
	t_interpreter_get_output_tensor interpreter_get_output_tensor;
	t_tensor_type tensor_type;
	t_tensor_name tensor_name;
	t_tensor_num_dims tensor_num_dims;
	t_tensor_dim tensor_dim;
	t_tensor_byte_size tensor_byte_size;
	t_tensor_copy_from_buffer tensor_copy_from_buffer;
	t_tensor_copy_to_buffer tensor_copy_to_buffer;
};

struct tflite_lib {
	void *h;          // dlopen handle
	struct tflite_fn t; // resolved symbols
};

static int resolve(struct tflite_fn *t, void *h, char *err, int errlen) {
#define SYM(f, name) do { \
		*(void **)(&t->f) = dlsym(h, name); \
		if (!t->f) { snprintf(err, errlen, "missing symbol %s", name); return -1; } \
	} while (0)
	SYM(model_create_from_file, "TfLiteModelCreateFromFile");
	SYM(model_delete, "TfLiteModelDelete");
	SYM(options_create, "TfLiteInterpreterOptionsCreate");
	SYM(options_delete, "TfLiteInterpreterOptionsDelete");
	SYM(options_set_num_threads, "TfLiteInterpreterOptionsSetNumThreads");
	SYM(interpreter_create, "TfLiteInterpreterCreate");
	SYM(interpreter_delete, "TfLiteInterpreterDelete");
	SYM(interpreter_allocate_tensors, "TfLiteInterpreterAllocateTensors");
	SYM(interpreter_get_input_tensor_count, "TfLiteInterpreterGetInputTensorCount");
	SYM(interpreter_get_output_tensor_count, "TfLiteInterpreterGetOutputTensorCount");
	SYM(interpreter_get_input_tensor, "TfLiteInterpreterGetInputTensor");
	SYM(interpreter_get_output_tensor, "TfLiteInterpreterGetOutputTensor");
	SYM(tensor_type, "TfLiteTensorType");
	SYM(tensor_num_dims, "TfLiteTensorNumDims");
	SYM(tensor_dim, "TfLiteTensorDim");
	SYM(tensor_byte_size, "TfLiteTensorByteSize");
#undef SYM
	return 0;
}

// Tensor names and the execution API are not in every stock library.
// Missing symbols must not prevent Open and reading the FlatBuffer.
static void resolve_execution(struct tflite_fn *t, void *h) {
#define SYM(f, name) *(void **)(&t->f) = dlsym(h, name)
	SYM(tensor_name, "TfLiteTensorName");
	SYM(tensor_copy_from_buffer, "TfLiteTensorCopyFromBuffer");
	SYM(tensor_copy_to_buffer, "TfLiteTensorCopyToBuffer");
	SYM(interpreter_invoke, "TfLiteInterpreterInvoke");
	SYM(interpreter_resize_input_tensor, "TfLiteInterpreterResizeInputTensor");
#undef SYM
}

// The resolver is a separate optional ABI of the vendor libtflite.so. Its symbols
// are not resolved in tf_resolve, so that old libraries keep the basic API.
static int resolve_custom_resolver(struct tflite_fn *t, void *h, char *err, int errlen) {
#define SYM(f, name) do { \
		*(void **)(&t->f) = dlsym(h, name); \
		if (!t->f) { snprintf(err, errlen, "missing symbol %s", name); return -1; } \
	} while (0)
	SYM(custom_op_resolver_create, "TfLiteCustomOpResolverCreate");
	SYM(custom_op_resolver_delete, "TfLiteCustomOpResolverDelete");
	SYM(add_custom_ops_registrators, "TfLiteAddCustomOpsRegistrators");
	SYM(interpreter_create_with_custom_resolver, "TfLiteInterpreterCreateWithCustomResolver");
	SYM(enable_xnnpack_delegate, "TfLiteEnableXnnPackDelegate");
	SYM(enable_nnapi_delegate, "TfLiteEnableNnApiDelegate");
#undef SYM
	return 0;
}

struct tflite_lib *cht_open(const char *path, char *err, int errlen) {
	void *h = dlopen(path, RTLD_NOW | RTLD_LOCAL);
	if (!h) {
		snprintf(err, errlen, "dlopen: %s", dlerror());
		return NULL;
	}
	struct tflite_lib *l = (struct tflite_lib *)calloc(1, sizeof(*l));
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
	resolve_execution(&l->t, h);
	return l;
}

void cht_close(struct tflite_lib *l) {
	if (!l) return;
	dlclose(l->h);
	free(l);
}

int cht_resolve_custom_resolver(struct tflite_lib *l, char *err, int errlen) { return resolve_custom_resolver(&l->t, l->h, err, errlen); }

// ---- trampolines ----
TfLiteModel *cht_model_create_from_file(struct tflite_lib *l, const char *path) { return l->t.model_create_from_file(path); }
void cht_model_delete(struct tflite_lib *l, TfLiteModel *m) { l->t.model_delete(m); }
TfLiteInterpreterOptions *cht_options_create(struct tflite_lib *l) { return l->t.options_create(); }
void cht_options_delete(struct tflite_lib *l, TfLiteInterpreterOptions *o) { l->t.options_delete(o); }
void cht_options_set_num_threads(struct tflite_lib *l, TfLiteInterpreterOptions *o, int32_t n) { l->t.options_set_num_threads(o, n); }
TfLiteInterpreter *cht_interpreter_create(struct tflite_lib *l, const TfLiteModel *m, const TfLiteInterpreterOptions *o) { return l->t.interpreter_create(m, o); }
void cht_interpreter_delete(struct tflite_lib *l, TfLiteInterpreter *i) { l->t.interpreter_delete(i); }
TfLiteStatus cht_interpreter_allocate_tensors(struct tflite_lib *l, TfLiteInterpreter *i) { return l->t.interpreter_allocate_tensors(i); }
int cht_has_interpreter_invoke(struct tflite_lib *l) { return l->t.interpreter_invoke != NULL; }
TfLiteStatus cht_interpreter_invoke(struct tflite_lib *l, TfLiteInterpreter *i) { return l->t.interpreter_invoke(i); }
int cht_has_interpreter_resize_input_tensor(struct tflite_lib *l) { return l->t.interpreter_resize_input_tensor != NULL; }
TfLiteStatus cht_interpreter_resize_input_tensor(struct tflite_lib *l, TfLiteInterpreter *i, int32_t index, const int32_t *dims, int32_t dims_size) { return l->t.interpreter_resize_input_tensor(i, index, dims, dims_size); }
void *cht_custom_op_resolver_create(struct tflite_lib *l, const char *tag) { return l->t.custom_op_resolver_create(tag); }
void cht_custom_op_resolver_delete(struct tflite_lib *l, void *r) { l->t.custom_op_resolver_delete(r); }
void cht_add_custom_ops_registrators(struct tflite_lib *l, TfLiteInterpreterOptions *o) { l->t.add_custom_ops_registrators(o); }
TfLiteInterpreter *cht_interpreter_create_with_custom_resolver(struct tflite_lib *l, const TfLiteModel *m, void *r, const TfLiteInterpreterOptions *o) { return l->t.interpreter_create_with_custom_resolver(m, r, o); }
int cht_enable_xnnpack_delegate(struct tflite_lib *l, void *r) { return l->t.enable_xnnpack_delegate(r); }
int cht_enable_nnapi_delegate(struct tflite_lib *l, void *r) { return l->t.enable_nnapi_delegate(r); }
int32_t cht_get_input_tensor_count(struct tflite_lib *l, const TfLiteInterpreter *i) { return l->t.interpreter_get_input_tensor_count(i); }
int32_t cht_get_output_tensor_count(struct tflite_lib *l, const TfLiteInterpreter *i) { return l->t.interpreter_get_output_tensor_count(i); }
const TfLiteTensor *cht_get_input_tensor(struct tflite_lib *l, const TfLiteInterpreter *i, int32_t n) { return l->t.interpreter_get_input_tensor(i, n); }
const TfLiteTensor *cht_get_output_tensor(struct tflite_lib *l, const TfLiteInterpreter *i, int32_t n) { return l->t.interpreter_get_output_tensor(i, n); }
int cht_tensor_type(struct tflite_lib *l, const TfLiteTensor *t) { return l->t.tensor_type(t); }
const char *cht_tensor_name(struct tflite_lib *l, const TfLiteTensor *t) { return l->t.tensor_name ? l->t.tensor_name(t) : NULL; }
int32_t cht_tensor_num_dims(struct tflite_lib *l, const TfLiteTensor *t) { return l->t.tensor_num_dims(t); }
int32_t cht_tensor_dim(struct tflite_lib *l, const TfLiteTensor *t, int32_t n) { return l->t.tensor_dim(t, n); }
size_t cht_tensor_byte_size(struct tflite_lib *l, const TfLiteTensor *t) { return l->t.tensor_byte_size(t); }
int cht_has_tensor_copy_from_buffer(struct tflite_lib *l) { return l->t.tensor_copy_from_buffer != NULL; }
TfLiteStatus cht_tensor_copy_from_buffer(struct tflite_lib *l, TfLiteTensor *t, const void *data, size_t size) { return l->t.tensor_copy_from_buffer(t, data, size); }
int cht_has_tensor_copy_to_buffer(struct tflite_lib *l) { return l->t.tensor_copy_to_buffer != NULL; }
TfLiteStatus cht_tensor_copy_to_buffer(struct tflite_lib *l, const TfLiteTensor *t, void *data, size_t size) { return l->t.tensor_copy_to_buffer(t, data, size); }
