//go:build !js

package sdk

// MetricKit's reports in the exit diagnostics file (exit_diagnostics_metrickit.go),
// support 8190: a line per record that says why the app's process ended and
// nothing else -- no call stack, address, path, id or unbounded text, even
// from a payload built to carry them -- a payload logged once however often
// it comes, and json that is not a payload writing nothing.

import (
	"fmt"
	"testing"
	"time"
)

// A crash payload as MXDiagnosticPayload.jsonRepresentation writes one: the
// diagnostic's facts in its diagnosticMetaData, beside a call stack tree, the
// memory region of the bad access, and the device's type and region. Every
// id, address and name in it is synthetic.
const testingMetricKitCrashPayload = `{
  "timeStampEnd" : "2026-11-10 13:19:00 +0000",
  "crashDiagnostics" : [
    {
      "version" : "1.0.0",
      "callStackTree" : {
        "callStackPerThread" : true,
        "callStacks" : [
          {
            "threadAttributed" : true,
            "callStackRootFrames" : [
              {
                "binaryUUID" : "70B89F27-1634-3580-A695-57CDB41D7743",
                "offsetIntoBinaryTextSegment" : 165304,
                "sampleCount" : 1,
                "binaryName" : "ExampleApp",
                "address" : 7170766264,
                "subFrames" : [
                  {
                    "binaryUUID" : "4E1C2B3A-5D6F-3789-8A9B-0C1D2E3F4A5B",
                    "offsetIntoBinaryTextSegment" : 9832,
                    "sampleCount" : 1,
                    "binaryName" : "libsystem_kernel.dylib",
                    "address" : 6979321212
                  }
                ]
              }
            ]
          }
        ]
      },
      "diagnosticMetaData" : {
        "appBuildVersion" : "4512",
        "appVersion" : "2026.11.3",
        "regionFormat" : "US",
        "exceptionType" : 1,
        "osVersion" : "iPhone OS 26.1 (23B85)",
        "deviceType" : "iPhone17,1",
        "exceptionCode" : 1,
        "signal" : 11,
        "pid" : 98765,
        "bundleIdentifier" : "com.example.app",
        "isTestFlightApp" : false,
        "lowPowerModeEnabled" : false,
        "platformArchitecture" : "arm64e",
        "virtualMemoryRegionInfo" : "0x0000000107a5c000 is not in any region.  Bytes before following region: 4000000000 REGION TYPE START - END [ VSIZE] PRT/MAX SHRMOD REGION DETAIL UNUSED SPACE AT START ---> __TEXT 0000000100000000-0000000100008000 [ 32K] r-x/r-x SM=COW /private/var/containers/Bundle/Application/1F6E4C59-6A1E-4C3B-9E5D-0D2C5B1A7E33/ExampleApp.app/ExampleApp",
        "terminationReason" : "Namespace SIGNAL, Code 11 Segmentation fault: 11"
      }
    }
  ],
  "timeStampBegin" : "2026-11-10 13:19:00 +0000"
}`

const testingMetricKitCrashLine = `2026-11-10T13:19:00Z..2026-11-10T13:19:00Z metrickit crash process=com.example.app app=2026.11.3 build=4512 os="iPhone OS 26.1 (23B85)" exception_type=EXC_BAD_ACCESS(1) exception_code=0x1 signal=SIGSEGV(11) termination_reason="Namespace SIGNAL, Code 11 Segmentation fault: 11"`

// A day's metric payload as MXMetricPayload.jsonRepresentation writes one:
// the exit metric among the others, the device's type and region in its
// metaData, and a count of a later os's reason. One more key is not a count's.
const testingMetricKitMetricPayload = `{
  "appVersion" : "2026.11.3",
  "includesMultipleApplicationVersions" : false,
  "timeStampBegin" : "2026-11-09 00:00:00 +0000",
  "timeStampEnd" : "2026-11-09 23:59:00 +0000",
  "metaData" : {
    "appBuildVersion" : "4512",
    "osVersion" : "iPhone OS 26.1 (23B85)",
    "regionFormat" : "US",
    "deviceType" : "iPhone17,1",
    "platformArchitecture" : "arm64e"
  },
  "memoryMetrics" : {
    "peakMemoryUsage" : "180,000 kB",
    "averageSuspendedMemory" : {"averageValue" : "40,000 kB", "standardDeviation" : 0, "sampleCount" : 500}
  },
  "networkTransferMetrics" : {
    "cumulativeCellularDownload" : "80,000 kB",
    "cumulativeWifiDownload" : "1,000,000 kB"
  },
  "applicationExitMetrics" : {
    "foregroundExitData" : {
      "cumulativeBadAccessExitCount" : 0,
      "cumulativeAbnormalExitCount" : 0,
      "cumulativeMemoryResourceLimitExitCount" : 2,
      "cumulativeNormalAppExitCount" : 5,
      "cumulativeCPUResourceLimitExitCount" : 0,
      "cumulativeIllegalInstructionExitCount" : 0,
      "cumulativeAppWatchdogExitCount" : 1
    },
    "backgroundExitData" : {
      "cumulativeAppWatchdogExitCount" : 0,
      "cumulativeMemoryResourceLimitExitCount" : 0,
      "cumulativeBackgroundURLSessionCompletionTimeoutExitCount" : 0,
      "cumulativeBackgroundFetchCompletionTimeoutExitCount" : 0,
      "cumulativeAbnormalExitCount" : 0,
      "cumulativeSuspendedWithLockedFileExitCount" : 1,
      "cumulativeIllegalInstructionExitCount" : 0,
      "cumulativeMemoryPressureExitCount" : 7,
      "cumulativeBadAccessExitCount" : 0,
      "cumulativeCPUResourceLimitExitCount" : 0,
      "cumulativeBackgroundTaskAssertionTimeoutExitCount" : 0,
      "cumulativeNormalAppExitCount" : 0,
      "cumulativeNewReasonExitCount" : 3,
      "cumulative/Users/alice/ExitCount" : 9
    }
  }
}`

var testingMetricKitExitLines = []string{
	`2026-11-09T00:00:00Z..2026-11-09T23:59:00Z metrickit foreground_exits app=2026.11.3 build=4512 os="iPhone OS 26.1 (23B85)" total=8 normal=5 memory_resource_limit=2 app_watchdog=1`,
	`2026-11-09T00:00:00Z..2026-11-09T23:59:00Z metrickit background_exits app=2026.11.3 build=4512 os="iPhone OS 26.1 (23B85)" total=11 memory_pressure=7 suspended_with_locked_file=1 other=3`,
}

// The clock the pure tests run at.
var testingExitDiagnosticsNowMillis = time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC).UnixMilli()

// A time of the tests in unix milliseconds.
func testingUtcMillis(year int, month time.Month, day int, hour int, minute int) int64 {
	return time.Date(year, month, day, hour, minute, 0, 0, time.UTC).UnixMilli()
}

// A minimal crash payload whose termination reason names n, so each n is a
// payload of its own.
func testingMetricKitCrashPayloadNamed(n int) string {
	return fmt.Sprintf(`{"crashDiagnostics":[{"diagnosticMetaData":{"signal":6,"terminationReason":"abort %d"}}]}`, n)
}

// Every byte of the line is printable ascii.
func testingExitDiagnosticsLineIsPrintableAscii(line string) bool {
	for i := 0; i < len(line); i += 1 {
		if line[i] < 0x20 || 0x7e < line[i] {
			return false
		}
	}
	return true
}

// The upload's tests name the file by its literal name; it is this one.
func TestExitDiagnosticsFileName(t *testing.T) {
	if exitDiagnosticsFileName != testingExitDiagnosticsFileName {
		t.Fatalf("exitDiagnosticsFileName = %q, the upload tests name %q", exitDiagnosticsFileName, testingExitDiagnosticsFileName)
	}
}
