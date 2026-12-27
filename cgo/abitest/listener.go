package abitest

/*
#include <stdint.h>
#include <stdatomic.h>
#include <stdlib.h>

static void listener_count(void* user_data) {
	atomic_fetch_add((atomic_int*)user_data, 1);
}

static void* listener_count_function(void) {
	return (void*)listener_count;
}

static int listener_count_of(void* user_data) {
	return atomic_load((atomic_int*)user_data);
}
*/
import "C"

import (
	"unsafe"
)

// A C callback that takes its user data alone, and how often it was called.
type Counter struct {
	userData unsafe.Pointer
}

func NewCounter() *Counter {
	return &Counter{userData: C.calloc(1, C.sizeof_atomic_int)}
}

func (self *Counter) UserData() unsafe.Pointer {
	return self.userData
}

func (self *Counter) Function() unsafe.Pointer {
	return C.listener_count_function()
}

func (self *Counter) Count() int {
	return int(C.listener_count_of(self.userData))
}

func (self *Counter) Free() {
	C.free(self.userData)
}
