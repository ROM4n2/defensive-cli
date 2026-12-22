package gate

import "fmt"

func ciProbeVetFailure() {
	fmt.Printf("%d", "not-an-integer")
}
