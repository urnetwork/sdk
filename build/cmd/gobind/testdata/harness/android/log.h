// The part of android/log.h the generated Android binding uses (harness.c).
#ifndef GOBIND_TEST_ANDROID_LOG_H
#define GOBIND_TEST_ANDROID_LOG_H

#define ANDROID_LOG_INFO 4
#define ANDROID_LOG_ERROR 6
#define ANDROID_LOG_FATAL 7

int __android_log_print(int priority, const char *tag, const char *format, ...);

#endif
