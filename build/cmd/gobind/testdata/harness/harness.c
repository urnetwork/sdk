// The binding of testdata/callbacks under a stand-in for ART: two callbacks from
// Go, the first of which throws.
//
// The stand-in keeps the one rule of ART's the binding depends on: a method
// called while an exception is pending does not run, and answers null. The
// first argument names the thread the calls come from: "go", one the binding
// attaches itself, or "java", one Java made. Standard output says what
// happened; a process killed by abort is the crash of the reports.

#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <android/log.h>
#include "seq.h"
#include "_cgo_export.h"
#include "callbacks.h"

extern void Java_go_Seq_init(JNIEnv *env, jclass clazz);
extern void Java_callbacks_Callbacks__1init(JNIEnv *env, jclass clazz);

// Java's side: two callback objects and their Seq.Ref objects
#define THROWING_REFNUM 42
#define PLAIN_REFNUM 43
static char throwing_callback[] = "throwing callback";
static char plain_callback[] = "plain callback";
static char throwing_ref[] = "Ref of the throwing callback";
static char plain_ref[] = "Ref of the plain callback";
static char exception[] = "java.lang.IllegalStateException: thrown by the test";
static char stack_string[] = "java.lang.String stack";

static __thread jthrowable pending;
static __thread int attached;
static int plain_calls;

int __android_log_print(int priority, const char *tag, const char *format, ...) {
	va_list args;
	va_start(args, format);
	printf("logcat %d %s: ", priority, tag);
	vprintf(format, args);
	printf("\n");
	va_end(args);
	// abort does not flush
	fflush(stdout);
	return 1;
}

void DestroyRef(int32_t refnum) {}
void IncGoRef(int32_t refnum) {}
void proxycallbacks_Callback_Result(int32_t refnum) {}
void callbackExceptionThrown(char *stack) { printf("sdk log: a callback threw: %s\n", stack); }

// a name is its own id
static jclass find_class(JNIEnv *env, const char *name) { return (jclass)strdup(name); }
static jmethodID method_id(JNIEnv *env, jclass clazz, const char *name, const char *sig) { return (jmethodID)strdup(name); }
static jfieldID field_id(JNIEnv *env, jclass clazz, const char *name, const char *sig) { return (jfieldID)strdup(name); }
static jobject global_ref(JNIEnv *env, jobject o) { return o; }
static void delete_local_ref(JNIEnv *env, jobject o) {}
static jthrowable exception_occurred(JNIEnv *env) { return pending; }
static void exception_describe(JNIEnv *env) { printf("described: %s\n", (char *)pending); }
static void exception_clear(JNIEnv *env) { pending = NULL; }
static jboolean exception_check(JNIEnv *env) { return pending != NULL; }
static jint throw_exception(JNIEnv *env, jthrowable exc) { pending = exc; return 0; }
static jint push_local_frame(JNIEnv *env, jint capacity) { return 0; }
static jobject pop_local_frame(JNIEnv *env, jobject result) { return result; }

static void call_void_method(JNIEnv *env, jobject o, jmethodID method, ...) {
	if (pending != NULL) {
		return;
	}
	if (o == throwing_callback) {
		pending = exception;
	} else if (o == plain_callback) {
		plain_calls += 1;
	}
}

static jobject call_static_object_method(JNIEnv *env, jclass clazz, jmethodID method, ...) {
	if (pending != NULL) {
		return NULL;
	}
	va_list args;
	va_start(args, method);
	jobject result = NULL;
	if (strcmp(method, "getRef") == 0) {
		jint refnum = va_arg(args, jint);
		result = refnum == THROWING_REFNUM ? throwing_ref : plain_ref;
	} else if (strcmp(method, "getStackTraceString") == 0) {
		result = va_arg(args, jobject) == exception ? stack_string : NULL;
	}
	va_end(args);
	return result;
}

static void call_static_void_method(JNIEnv *env, jclass clazz, jmethodID method, ...) {}
static jint call_static_int_method(JNIEnv *env, jclass clazz, jmethodID method, ...) { return 0; }
static jobject object_field(JNIEnv *env, jobject o, jfieldID field) {
	return o == throwing_ref ? throwing_callback : plain_callback;
}
static const char *string_utf_chars(JNIEnv *env, jstring s, jboolean *copy) { return exception; }
static void release_string_utf_chars(JNIEnv *env, jstring s, const char *chars) {}

static jint java_vm(JNIEnv *env, JavaVM **vm);

static const struct JNINativeInterface native_interface = {
	.FindClass = find_class,
	.Throw = throw_exception,
	.ExceptionOccurred = exception_occurred,
	.ExceptionDescribe = exception_describe,
	.ExceptionClear = exception_clear,
	.ExceptionCheck = exception_check,
	.PushLocalFrame = push_local_frame,
	.PopLocalFrame = pop_local_frame,
	.NewGlobalRef = global_ref,
	.DeleteLocalRef = delete_local_ref,
	.GetMethodID = method_id,
	.GetStaticMethodID = method_id,
	.GetFieldID = field_id,
	.GetObjectField = object_field,
	.CallVoidMethod = call_void_method,
	.CallStaticObjectMethod = call_static_object_method,
	.CallStaticIntMethod = call_static_int_method,
	.CallStaticVoidMethod = call_static_void_method,
	.GetStringUTFChars = string_utf_chars,
	.ReleaseStringUTFChars = release_string_utf_chars,
	.GetJavaVM = java_vm,
};
static JNIEnv env_table = &native_interface;

static jint get_env(JavaVM *vm, void **env, jint version) {
	*env = &env_table;
	return attached ? JNI_OK : JNI_EDETACHED;
}
static jint attach(JavaVM *vm, JNIEnv **env, void *args) {
	attached = 1;
	*env = &env_table;
	return JNI_OK;
}
static jint detach(JavaVM *vm) { return JNI_OK; }
static const struct JNIInvokeInterface invoke_interface = {
	.GetEnv = get_env,
	.AttachCurrentThread = attach,
	.DetachCurrentThread = detach,
};
static JavaVM vm_table = &invoke_interface;
static jint java_vm(JNIEnv *env, JavaVM **vm) {
	*vm = &vm_table;
	return 0;
}

// what Go does for callback.Result(): the refnum is counted up, then the call
static void call_back(int32_t refnum) {
	go_seq_inc_ref(refnum);
	cproxycallbacks_Callback_Result(refnum);
}

static void *go_thread(void *unused) {
	call_back(THROWING_REFNUM);
	call_back(PLAIN_REFNUM);
	printf("the second callback ran %d times, exception pending %d\n", plain_calls, pending != NULL);
	return NULL;
}

static void *java_thread(void *unused) {
	attached = 1;
	call_back(THROWING_REFNUM);
	printf("exception pending %d\n", pending != NULL);
	return NULL;
}

int main(int argc, char **argv) {
	// Java loads the library on a thread of its own
	attached = 1;
	Java_go_Seq_init(&env_table, NULL);
	Java_callbacks_Callbacks__1init(&env_table, NULL);
	pthread_t thread;
	pthread_create(&thread, NULL, strcmp(argv[1], "go") == 0 ? go_thread : java_thread, NULL);
	pthread_join(thread, NULL);
	return 0;
}
