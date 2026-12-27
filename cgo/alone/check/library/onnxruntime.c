// onnxruntime.c -- stands in for Microsoft's ONNX Runtime 1.23.2 in the journeys, with the part of its C API that the core's
// binding calls (sidecar infer_engine_classify_ort.go), at its places in OrtApi. It opens a model that ../main.go made: the
// word URCHECK1, a count, and the token ids of the words that the model takes for injected instructions. A window that holds
// them is malicious, any other is not. A file of another kind doesn't open, a table of another version is not given.
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define PUBLIC __attribute__((visibility("default")))
#define API_VERSION 23
#define ENTRIES 120
#define WORDS_MAX 64
#define TYPE_FLOAT 1
#define TYPE_INT64 7

typedef struct { int code; char message[128]; } Status;
typedef struct { int64_t ids[WORDS_MAX]; uint32_t count; } Session;
typedef struct { int type; int64_t shape[2]; void *data; } Value;

static Status *fail(const char *message) {
  Status *status = calloc(1, sizeof *status);
  status->code = 1;
  snprintf(status->message, sizeof status->message, "%s", message);
  return status;
}

static int status_code(const Status *status) { return status->code; }
static const char *status_message(const Status *status) { return status->message; }
static void release(void *thing) { free(thing); }

static Status *create_env(int level, const char *id, void **env) {
  (void)level, (void)id;
  *env = calloc(1, 1);
  return NULL;
}
static Status *disable_telemetry(void *env) { (void)env; return NULL; }
static Status *create_options(void **options) { *options = calloc(1, 1); return NULL; }
static Status *set_threads(void *options, int count) {
  (void)options;
  return 0 < count ? NULL : fail("no thread to run on");
}

static Status *create_session(void *env, const char *path, const void *options, Session **session) {
  (void)env, (void)options;
  FILE *file = fopen(path, "rb");
  if (!file) return fail("the model's file doesn't open");
  char word[8];
  Session *opened = calloc(1, sizeof *opened);
  int whole = fread(word, 1, sizeof word, file) == sizeof word && !memcmp(word, "URCHECK1", sizeof word) &&
              fread(&opened->count, sizeof opened->count, 1, file) == 1 && 0 < opened->count && opened->count <= WORDS_MAX &&
              fread(opened->ids, sizeof opened->ids[0], opened->count, file) == opened->count;
  fclose(file);
  if (!whole) {
    free(opened);
    return fail("the file is no model");
  }
  *session = opened;
  return NULL;
}
static Status *input_count(const Session *session, size_t *count) { (void)session; *count = 2; return NULL; }
static Status *output_count(const Session *session, size_t *count) { (void)session; *count = 1; return NULL; }
static Status *default_allocator(void **allocator) { static char one; *allocator = &one; return NULL; }

static Value *make(int type, int64_t rows, int64_t columns, size_t size) {
  Value *value = calloc(1, sizeof *value);
  value->type = type, value->shape[0] = rows, value->shape[1] = columns;
  value->data = calloc((size_t)(rows * columns), size);
  return value;
}
static Status *create_tensor(void *allocator, const int64_t *shape, size_t length, int type, Value **value) {
  (void)allocator;
  if (length != 2 || type != TYPE_INT64 || shape[0] != 1 || shape[1] < 1) return fail("a tensor that is no window");
  *value = make(type, shape[0], shape[1], sizeof(int64_t));
  return NULL;
}
static void release_value(Value *value) {
  if (value) free(value->data);
  free(value);
}
static Status *tensor_data(Value *value, void **data) { *data = value->data; return NULL; }
// a tensor's own type and shape: the info is a copy, which its caller gives back
static Status *tensor_info(const Value *value, Value **info) {
  *info = malloc(sizeof **info);
  **info = *value;
  return NULL;
}
static Status *element_type(const Value *info, int *type) { *type = info->type; return NULL; }
static Status *dimension_count(const Value *info, size_t *count) { (void)info; *count = 2; return NULL; }
static Status *dimensions(const Value *info, int64_t *shape, size_t length) {
  if (length != 2) return fail("another number of dimensions");
  memcpy(shape, info->shape, sizeof info->shape);
  return NULL;
}

static Status *run(Session *session, const void *options, const char *const *names, const Value *const *inputs, size_t count,
                   const char *const *output_names, size_t outputs_count, Value **outputs) {
  (void)options;
  if (count != 2 || strcmp(names[0], "input_ids") || strcmp(names[1], "attention_mask") || outputs_count != 1 ||
      strcmp(output_names[0], "logits"))
    return fail("other tensors than the model's");
  const int64_t *ids = inputs[0]->data;
  int found = 0;
  for (int64_t at = 0; at + session->count <= inputs[0]->shape[1] && !found; at++)
    found = !memcmp(ids + at, session->ids, session->count * sizeof *ids);
  outputs[0] = make(TYPE_FLOAT, 1, 2, sizeof(float));
  float *logits = outputs[0]->data;
  logits[found] = 9, logits[!found] = -9;
  return NULL;
}

static const void *table[ENTRIES] = {
    [1] = status_code,      [2] = status_message,   [3] = create_env,       [6] = disable_telemetry, [7] = create_session,
    [9] = run,              [10] = create_options,  [24] = set_threads,     [30] = input_count,      [31] = output_count,
    [48] = create_tensor,   [51] = tensor_data,     [60] = element_type,    [61] = dimension_count,  [62] = dimensions,
    [65] = tensor_info,     [78] = default_allocator, [92] = release,       [93] = release,          [95] = release,
    [96] = release_value,   [99] = release,         [100] = release,
};

static const void *get_api(uint32_t version) { return version == API_VERSION ? table : NULL; }
static const char *version_string(void) { return "1.23.2"; }

PUBLIC const void *OrtGetApiBase(void) {
  static const void *base[2] = {get_api, version_string};
  return base;
}
