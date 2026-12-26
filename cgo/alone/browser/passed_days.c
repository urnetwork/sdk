// passed_days.c -- the days that have passed for the journeys (sidecar's sidecartest/passeddays), in the browser: it is the
// machine's clock that is ahead, for the server and every app together, so Chromium reads it with those days as well. It is
// loaded with LD_PRELOAD by the journeys' own app-browser alone, and no page is told anything.
//
//	cc -shared -fPIC -O2 -o passed_days.so passed_days.c

#define _GNU_SOURCE
#include <stdlib.h>
#include <sys/syscall.h>
#include <sys/time.h>
#include <time.h>
#include <unistd.h>

static long passed;

__attribute__((constructor)) static void read_passed(void) {
	const char *seconds = getenv("URNETWORK_ALONE_PASSED_SECONDS");
	if (seconds) {
		passed = strtol(seconds, NULL, 10);
	}
}

int clock_gettime(clockid_t id, struct timespec *at) {
	int failed = syscall(SYS_clock_gettime, id, at);
	if (!failed && (id == CLOCK_REALTIME || id == CLOCK_REALTIME_COARSE)) {
		at->tv_sec += passed;
	}
	return failed;
}

int gettimeofday(struct timeval *restrict at, void *restrict zone) {
	struct timespec now;
	(void)zone;
	clock_gettime(CLOCK_REALTIME, &now);
	at->tv_sec = now.tv_sec;
	at->tv_usec = now.tv_nsec / 1000;
	return 0;
}

time_t time(time_t *at) {
	struct timespec now;
	clock_gettime(CLOCK_REALTIME, &now);
	if (at) {
		*at = now.tv_sec;
	}
	return now.tv_sec;
}
