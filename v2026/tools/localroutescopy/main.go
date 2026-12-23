// Fails an app's build when its copy of the sdk's local destinations is not
// the list the sdk exports (internal/localroutecopies). Each app's build.sh
// and the nightly (build/all/run.sh) run it from the sdk, against that app's
// checkout:
//
//	go -C ../sdk run ./tools/localroutescopy <android|apple|windows|linux> <app checkout>
//
// The sdk keeps one list of the destinations the tunnel never captures
// (tunnel_local_routes.go), and the apps that cannot ask the sdk for it keep a
// copy: Android's Always-on guard, which runs before first unlock, where the
// sdk cannot load; Windows' and Linux's compiled route tables and firewall
// permits; Apple's route test fixtures. Each copy is the sdk's list, or its
// complement, in the sdk's order. The check was an sdk test that read the app
// checkouts beside the sdk, so an app's change could fail the sdk's suite,
// and a suite with no app checkouts skipped it (owner 2026-12-21).
//
// The sdk's lists are read from tunnel_local_routes.go in the working
// directory, which go -C makes the sdk checkout, or in -sdk. Relative paths
// are from the working directory.
//
// Exit status: 0 when every copy is the sdk's list in the sdk's order; 1 when
// a copy differs, each named on a line of its own; 2 when the sdk's lists, the
// app's checkout or one of its copies cannot be read, or the app keeps none.
// go run exits 1 for any failure of the program and prints its status ("exit
// status 2").
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/urnetwork/sdk/v2026/internal/localroutecopies"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// The exit status of a check with the arguments: the verdict goes to stdout
// when every copy is in step, and each problem to stderr.
func run(args []string, stdout io.Writer, stderr io.Writer) int {
	flags := flag.NewFlagSet("localroutescopy", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sdkDirectory := flags.String("sdk", ".", "the sdk checkout whose "+localroutecopies.SdkSourceName+" is read")
	flags.Usage = func() {
		fmt.Fprintf(stderr, "usage: localroutescopy [-sdk <sdk>] <%s> <app checkout>\n", strings.Join(localroutecopies.Apps(), "|"))
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 2 {
		flags.Usage()
		return 2
	}
	app := flags.Arg(0)
	checkoutRoot := flags.Arg(1)
	cannotRead := func(err error) int {
		fmt.Fprintf(stderr, "localroutescopy: %v\n", err)
		return 2
	}

	if !slices.Contains(localroutecopies.Apps(), app) {
		flags.Usage()
		return cannotRead(fmt.Errorf("%q keeps no copy of the sdk's lists", app))
	}
	lists, err := localroutecopies.ReadSdkLists(*sdkDirectory)
	if err != nil {
		return cannotRead(err)
	}
	copyCount, differences, err := localroutecopies.Check(app, checkoutRoot, lists)
	if err != nil {
		return cannotRead(err)
	}

	if 0 < len(differences) {
		lines := []string{}
		for _, difference := range differences {
			lines = append(lines, difference.String())
		}
		slices.Sort(lines)
		for _, line := range lines {
			fmt.Fprintf(stderr, "differs: %s\n", line)
		}
		fmt.Fprintf(stderr, ""+
			"localroutescopy: %s: %d of %d copies differ from the sdk's lists (%s, checkout %s). "+
			"Each copy is the sdk's list (GetTunnelExcludedRoutesIpv4/Ipv6) or its complement (GetTunnelCaptureRoutesIpv4/Ipv6) in the sdk's order: "+
			"change the copy to the sdk's list, or, when the sdk's list changed, every app's copy with it.\n",
			app, len(differences), copyCount, localroutecopies.SdkSourceName, checkoutRoot)
		return 1
	}
	fmt.Fprintf(stdout, "localroutescopy: %s: %d copies, each the sdk's list in the sdk's order\n", app, copyCount)
	return 0
}
