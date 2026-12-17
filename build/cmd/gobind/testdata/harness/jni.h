// The part of jni.h the generated Android binding uses, for the host build of
// the tests' harness (harness.c).
#ifndef GOBIND_TEST_JNI_H
#define GOBIND_TEST_JNI_H

#include <stdint.h>
#include <stddef.h>

typedef uint8_t jboolean;
typedef int8_t jbyte;
typedef uint16_t jchar;
typedef int32_t jint;
typedef int64_t jlong;
typedef float jfloat;
typedef double jdouble;
typedef jint jsize;

typedef void *jobject;
typedef jobject jclass;
typedef jobject jstring;
typedef jobject jarray;
typedef jobject jbyteArray;
typedef jobject jthrowable;
typedef void *jmethodID;
typedef void *jfieldID;

#define JNI_OK 0
#define JNI_EDETACHED (-2)
#define JNI_ABORT 2
#define JNI_VERSION_1_6 0x00010006
#define JNIEXPORT
#define JNICALL

struct JNINativeInterface;
typedef const struct JNINativeInterface *JNIEnv;
struct JNIInvokeInterface;
typedef const struct JNIInvokeInterface *JavaVM;

struct JNINativeInterface {
	jclass (*FindClass)(JNIEnv *, const char *);
	jint (*Throw)(JNIEnv *, jthrowable);
	jthrowable (*ExceptionOccurred)(JNIEnv *);
	void (*ExceptionDescribe)(JNIEnv *);
	void (*ExceptionClear)(JNIEnv *);
	jboolean (*ExceptionCheck)(JNIEnv *);
	jint (*PushLocalFrame)(JNIEnv *, jint);
	jobject (*PopLocalFrame)(JNIEnv *, jobject);
	jobject (*NewGlobalRef)(JNIEnv *, jobject);
	void (*DeleteLocalRef)(JNIEnv *, jobject);
	jobject (*NewObject)(JNIEnv *, jclass, jmethodID, ...);
	jboolean (*IsInstanceOf)(JNIEnv *, jobject, jclass);
	jmethodID (*GetMethodID)(JNIEnv *, jclass, const char *, const char *);
	jmethodID (*GetStaticMethodID)(JNIEnv *, jclass, const char *, const char *);
	jfieldID (*GetFieldID)(JNIEnv *, jclass, const char *, const char *);
	jobject (*GetObjectField)(JNIEnv *, jobject, jfieldID);
	void (*CallVoidMethod)(JNIEnv *, jobject, jmethodID, ...);
	jobject (*CallStaticObjectMethod)(JNIEnv *, jclass, jmethodID, ...);
	jint (*CallStaticIntMethod)(JNIEnv *, jclass, jmethodID, ...);
	void (*CallStaticVoidMethod)(JNIEnv *, jclass, jmethodID, ...);
	jstring (*NewString)(JNIEnv *, const jchar *, jsize);
	jsize (*GetStringLength)(JNIEnv *, jstring);
	const jchar *(*GetStringChars)(JNIEnv *, jstring, jboolean *);
	void (*ReleaseStringChars)(JNIEnv *, jstring, const jchar *);
	const char *(*GetStringUTFChars)(JNIEnv *, jstring, jboolean *);
	void (*ReleaseStringUTFChars)(JNIEnv *, jstring, const char *);
	jsize (*GetArrayLength)(JNIEnv *, jarray);
	jbyteArray (*NewByteArray)(JNIEnv *, jsize);
	jbyte *(*GetByteArrayElements)(JNIEnv *, jbyteArray, jboolean *);
	void (*ReleaseByteArrayElements)(JNIEnv *, jbyteArray, jbyte *, jint);
	void (*SetByteArrayRegion)(JNIEnv *, jbyteArray, jsize, jsize, const jbyte *);
	jint (*GetJavaVM)(JNIEnv *, JavaVM **);
};

struct JNIInvokeInterface {
	jint (*GetEnv)(JavaVM *, void **, jint);
	jint (*AttachCurrentThread)(JavaVM *, JNIEnv **, void *);
	jint (*DetachCurrentThread)(JavaVM *);
};

#endif
