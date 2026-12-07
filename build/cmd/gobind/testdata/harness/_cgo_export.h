// The Go functions the generated c code calls, as cgo declares them; the
// harness defines them.
#include <stdint.h>
#include "seq_android.h"

extern void DestroyRef(int32_t refnum);
extern void IncGoRef(int32_t refnum);
extern void proxycallbacks_Callback_Result(int32_t refnum);
extern void callbackExceptionThrown(char *stack);
