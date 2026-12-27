// SPDX-License-Identifier: MPL-2.0

// A stand-in for Google's LiteRT-LM on the journeys' computer: the functions of its C API 1.2 that sidecar's
// infer_engine_litert.go calls, with their signatures. It computes nothing. What it knows stands in the model's file alone
// (../main.go), so an answer proves that the app fetched that file, checked it and handed it over.
//
// It refuses what the real library refuses: a file whose name doesn't end in .litertlm, one that doesn't begin as a model
// does, and a message that is no JSON object. An answer comes as the real one's does: a chunk for each word on a thread of
// the library's own, then a final chunk without text that says why the turn ended and how many words there were.

#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define API __attribute__((visibility("default")))

enum { OK = 0, CANCELLED = 1, INVALID_ARGUMENT = 3, NOT_FOUND = 5, FAILED_PRECONDITION = 9 };

// where the answers begin in a model's file, and how long they may be
enum { KNOWS_AT = 64, KNOWS_SIZE = 4096 };

static __thread char last_error[256];

static int fail(int status, const char *text) {
	snprintf(last_error, sizeof last_error, "%s", text);
	return status;
}

typedef struct {
	char *model_path;
	char *backend;
	int max_num_tokens;
} settings_t;

typedef struct {
	char knows[KNOWS_SIZE + 1];
	int max_num_tokens;
} engine_t;

typedef struct {
	// how much the conversation holds before its first turn, in bytes
	size_t held;
} config_t;

typedef struct {
	const char *text;
	const char *error;
	const char *finish_reason;
	const char *stats;
	bool final;
} chunk_t;

typedef void (*callback_t)(void *data, const chunk_t *chunk);

typedef struct {
	engine_t *engine;
	pthread_mutex_t lock;
	bool cancelled;
	bool running;
	pthread_t thread;
	bool has_thread;
	size_t held;
	int max_output;
	char answer[KNOWS_SIZE];
	callback_t callback;
	void *callback_data;
} conversation_t;

typedef struct {
	int max_output;
} args_t;

static char *copy(const char *text) {
	return strdup(text ? text : "");
}

static bool ends_with(const char *text, const char *end) {
	size_t length = strlen(text), end_length = strlen(end);
	return end_length <= length && strcmp(text + length - end_length, end) == 0;
}

static int make(size_t size, void **out) {
	if (!out)
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: no place for the result");
	*out = calloc(1, size);
	return OK;
}

// For what the journeys' answers don't depend on: a handle that holds nothing.
#define EMPTY_HANDLE(name)                                              \
	API int litert_lm_##name##_create(void **out) { return make(1, out); } \
	API void litert_lm_##name##_delete(void *handle) { free(handle); }

API int litert_lm_get_api_version(int *major, int *minor, int *patch) {
	*major = 1, *minor = 2, *patch = 0;
	return OK;
}

API int litert_lm_set_min_log_level(int level) { return OK; }

API const char *litert_lm_get_last_error_message(void) { return last_error; }

API int litert_lm_engine_settings_create(const char *model_path, const char *backend, const char *vision, const char *audio, settings_t **out) {
	if (!model_path || !*model_path || !backend || strcmp(backend, "cpu") != 0)
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: a model's path and the backend cpu are wanted");
	int status = make(sizeof(settings_t), (void **)out);
	if (status == OK)
		(*out)->model_path = copy(model_path), (*out)->backend = copy(backend);
	return status;
}

API int litert_lm_engine_settings_set_max_num_tokens(settings_t *settings, int count) {
	settings->max_num_tokens = count;
	return OK;
}

API int litert_lm_engine_settings_set_cache_dir(settings_t *settings, const char *directory) {
	if (!directory || strcmp(directory, ":nocache") != 0)
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: the engine is to write no cache");
	return OK;
}

API void litert_lm_engine_settings_delete(settings_t *settings) {
	free(settings->model_path);
	free(settings->backend);
	free(settings);
}

API int litert_lm_engine_create(const settings_t *settings, engine_t **out) {
	if (!ends_with(settings->model_path, ".litertlm"))
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: Unsupported or unknown file format.");
	FILE *file = fopen(settings->model_path, "rb");
	if (!file)
		return fail(NOT_FOUND, "NOT_FOUND: Failed to open the model's file");
	char head[KNOWS_AT] = {0};
	engine_t *engine = calloc(1, sizeof(engine_t));
	size_t head_size = fread(head, 1, sizeof head, file), size = fread(engine->knows, 1, KNOWS_SIZE, file);
	fclose(file);
	if (head_size != sizeof head || size == 0 || memcmp(head, "LITERTLM", 8) != 0) {
		free(engine);
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: Unsupported or unknown file format.");
	}
	engine->max_num_tokens = settings->max_num_tokens;
	*out = engine;
	return OK;
}

API void litert_lm_engine_delete(engine_t *engine) { free(engine); }

API int litert_lm_sampler_params_create(int type, void **out) { return make(1, out); }
API int litert_lm_sampler_params_set_top_k(void *params, int top_k) { return OK; }
API int litert_lm_sampler_params_set_top_p(void *params, float top_p) { return OK; }
API int litert_lm_sampler_params_set_temperature(void *params, float temperature) { return OK; }
API void litert_lm_sampler_params_delete(void *params) { free(params); }

EMPTY_HANDLE(session_config)
API int litert_lm_session_config_set_sampler_params(void *config, const void *params) { return OK; }

EMPTY_HANDLE(thinking_config)
API int litert_lm_thinking_config_set_enable_thinking(void *config, bool enable) { return OK; }

API int litert_lm_conversation_config_create(config_t **out) { return make(sizeof(config_t), (void **)out); }
API void litert_lm_conversation_config_delete(config_t *config) { free(config); }
API int litert_lm_conversation_config_set_session_config(config_t *config, const void *session_config) { return OK; }
API int litert_lm_conversation_config_set_enable_constrained_decoding(config_t *config, bool enable) { return OK; }
API int litert_lm_conversation_config_set_constraint_provider(config_t *config, int provider) { return OK; }
API int litert_lm_conversation_config_set_thinking_config(config_t *config, const void *thinking_config) { return OK; }

static int hold(config_t *config, const char *json) {
	if (!json || *json != '[')
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: a JSON array is wanted");
	config->held += strlen(json);
	return OK;
}

API int litert_lm_conversation_config_set_system_message(config_t *config, const char *json) { return hold(config, json); }
API int litert_lm_conversation_config_set_messages(config_t *config, const char *json) { return hold(config, json); }
API int litert_lm_conversation_config_set_tools(config_t *config, const char *json) { return hold(config, json); }

API int litert_lm_conversation_create(engine_t *engine, const config_t *config, conversation_t **out) {
	int status = make(sizeof(conversation_t), (void **)out);
	if (status == OK) {
		(*out)->engine = engine;
		(*out)->held = config ? config->held : 0;
		pthread_mutex_init(&(*out)->lock, NULL);
	}
	return status;
}

static void end_thread(conversation_t *conversation) {
	if (conversation->has_thread)
		pthread_join(conversation->thread, NULL);
	conversation->has_thread = false;
}

API void litert_lm_conversation_delete(conversation_t *conversation) {
	end_thread(conversation);
	pthread_mutex_destroy(&conversation->lock);
	free(conversation);
}

API int litert_lm_conversation_get_token_count(conversation_t *conversation, size_t *out) {
	// about four letters a token
	*out = conversation->held / 4;
	return OK;
}

API int litert_lm_conversation_cancel_process(conversation_t *conversation) {
	pthread_mutex_lock(&conversation->lock);
	conversation->cancelled = true;
	pthread_mutex_unlock(&conversation->lock);
	return OK;
}

API int litert_lm_conversation_optional_args_create(args_t **out) { return make(sizeof(args_t), (void **)out); }
API void litert_lm_conversation_optional_args_delete(args_t *args) { free(args); }
API int litert_lm_conversation_optional_args_set_max_output_tokens(args_t *args, int count) {
	args->max_output = count;
	return OK;
}
API int litert_lm_conversation_optional_args_set_tool_choice(args_t *args, const char *json) { return OK; }
API int litert_lm_conversation_optional_args_set_constraint(args_t *args, int type, const char *constraint) { return OK; }

// What the model's file says to message: the line whose question the message has, "<question>|<answer>".
static void find_answer(const engine_t *engine, const char *message, char *answer, size_t size) {
	snprintf(answer, size, "Nothing in this model's file says so.");
	for (const char *line = engine->knows; *line;) {
		const char *end = strchr(line, '\n'), *bar = strchr(line, '|');
		if (!end || !bar || end < bar)
			return;
		char question[256];
		snprintf(question, sizeof question, "%.*s", (int)(bar - line), line);
		if (strstr(message, question)) {
			snprintf(answer, size, "%.*s", (int)(end - bar - 1), bar + 1);
			return;
		}
		line = end + 1;
	}
}

static void *answer_words(void *data) {
	conversation_t *conversation = data;
	int count = 0;
	bool cancelled = false, full = false;
	for (const char *word = conversation->answer; *word && !cancelled && !full;) {
		// a word with the space before it
		size_t length = 1 + strcspn(word + 1, " ");
		char text[KNOWS_SIZE + 128];
		snprintf(text, sizeof text, "{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"%.*s\"}]}", (int)length, word);
		chunk_t chunk = {.text = text};
		conversation->callback(conversation->callback_data, &chunk);
		word += length, count += 1;
		full = 0 < conversation->max_output && conversation->max_output <= count;
		pthread_mutex_lock(&conversation->lock);
		cancelled = conversation->cancelled;
		pthread_mutex_unlock(&conversation->lock);
	}
	char stats[128];
	snprintf(stats, sizeof stats, "{\"module_name\":\"LLM\",\"metrics\":{\"plain_steps\":%d},\"latencies_us\":{},\"substats\":[]}", count);
	pthread_mutex_lock(&conversation->lock);
	conversation->running = false;
	pthread_mutex_unlock(&conversation->lock);
	chunk_t last = {.final = true, .stats = stats, .error = cancelled ? "CANCELLED: Process cancelled." : NULL,
		.finish_reason = cancelled ? NULL : full ? "max_output_tokens" : "stop"};
	conversation->callback(conversation->callback_data, &last);
	return NULL;
}

API int litert_lm_conversation_send_message_stream(conversation_t *conversation, const char *message, const char *extra_context, const args_t *args,
	callback_t callback, void *callback_data) {
	if (!message || *message != '{' || !callback)
		return fail(INVALID_ARGUMENT, "INVALID_ARGUMENT: a message is a JSON object");
	pthread_mutex_lock(&conversation->lock);
	bool busy = conversation->running;
	conversation->running = true;
	pthread_mutex_unlock(&conversation->lock);
	if (busy)
		return fail(FAILED_PRECONDITION, "FAILED_PRECONDITION: the conversation answers already");
	end_thread(conversation);
	find_answer(conversation->engine, message, conversation->answer, sizeof conversation->answer);
	conversation->held += strlen(message) + strlen(conversation->answer);
	conversation->max_output = args ? args->max_output : 0;
	conversation->callback = callback;
	conversation->callback_data = callback_data;
	conversation->has_thread = pthread_create(&conversation->thread, NULL, answer_words, conversation) == 0;
	if (!conversation->has_thread) {
		conversation->running = false;
		return fail(FAILED_PRECONDITION, "FAILED_PRECONDITION: no thread to answer on");
	}
	return OK;
}

API int litert_lm_stream_chunk_get_text(const chunk_t *chunk, const char **out) {
	*out = chunk->text;
	return OK;
}
API int litert_lm_stream_chunk_is_final(const chunk_t *chunk, bool *out) {
	*out = chunk->final;
	return OK;
}
API int litert_lm_stream_chunk_get_error(const chunk_t *chunk, const char **out) {
	*out = chunk->error;
	return OK;
}
API int litert_lm_stream_chunk_get_finish_reason(const chunk_t *chunk, const char **out) {
	*out = chunk->finish_reason;
	return OK;
}
API int litert_lm_stream_chunk_get_executor_stats_json(const chunk_t *chunk, const char **out) {
	*out = chunk->stats;
	return OK;
}
