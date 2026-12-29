package structure

import (
	"reflect"
	"testing"
)

func TestDetectSubprocessRisks(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"clean", "import math\ndef f(x): return math.sqrt(x)\n", nil},
		{"import-subprocess", "import subprocess\nsubprocess.run(['echo', 'hi'])\n", []string{"subprocess"}},
		{"from-subprocess", "from subprocess import Popen\n", []string{"subprocess"}},
		{"os-system-call", "import os\nos.system('echo hi')\n", []string{"os.system"}},
		{"os-popen-call", "import os\nos.popen('ls')\n", []string{"os.popen"}},
		{"from-os-import", "from os import system, popen\n", []string{"os.popen", "os.system"}},
		{"multiple", "import os, subprocess\nos.system('a')\nos.popen('b')\n", []string{"os.popen", "os.system", "subprocess"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, prob := ParseSource([]byte(tc.src))
			if prob != nil {
				t.Fatalf("parse failed: %v", prob)
			}
			got := DetectSubprocessRisks(tree)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
