package structure

import (
	"reflect"
	"testing"
)

func TestResolvePackageImportsHandlesInitPyRelativeImports(t *testing.T) {
	known := map[string]bool{
		"pkg":          true,
		"pkg.helper":   true,
		"pkg.sub":      true,
		"pkg.sub.leaf": true,
		"pkg.other":    true,
		"top":          true,
	}
	cases := []struct {
		name      string
		mod       string
		isPackage bool
		src       string
		want      map[string]bool
	}{
		{
			name:      "top-level-pkg-init-relative-submodule",
			mod:       "pkg",
			isPackage: true,
			src:       "from .sub import leaf\nfrom . import helper\n",
			want:      map[string]bool{"pkg.sub": true, "pkg.sub.leaf": true, "pkg.helper": true},
		},
		{
			name:      "nested-pkg-init-relative-child-and-parent",
			mod:       "pkg.sub",
			isPackage: true,
			src:       "from . import leaf\nfrom .. import other\nfrom ..other import x\n",
			want:      map[string]bool{"pkg": true, "pkg.sub.leaf": true, "pkg.other": true},
		},
		{
			name:      "regular-module-relative-sibling-and-parent",
			mod:       "pkg.sub.leaf",
			isPackage: false,
			src:       "from .. import other\nfrom . import sibling\nimport top\n",
			want:      map[string]bool{"pkg": true, "pkg.sub": true, "pkg.other": true, "top": true},
		},
		{
			name:      "from-import-records-parent-package-init-edges",
			mod:       "tests.sub.test_math",
			isPackage: false,
			src:       "from pkg.sub.leaf import x\n",
			want:      map[string]bool{"pkg": true, "pkg.sub": true, "pkg.sub.leaf": true},
		},
		{
			name:      "regular-module-relative-above-root-does-not-resolve-invalid",
			mod:       "pkg.helper",
			isPackage: false,
			src:       "from ...other import x\nfrom ..other import y\n",
			want:      map[string]bool{},
		},
		{
			name:      "top-level-package-relative-above-root-invalid",
			mod:       "pkg",
			isPackage: true,
			src:       "from ..other import x\n",
			want:      map[string]bool{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, prob := ParseSource([]byte(tc.src))
			if prob != nil {
				t.Fatalf("parse failed: %v", prob)
			}
			got := ResolvePackageImports(tc.mod, tc.isPackage, tree, known)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectDynamicImportRisks(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "clean-static-imports",
			src:  "import os\nfrom pkg import helper\n# importlib mentioned in comment\nx = '__import__'\n",
			want: nil,
		},
		{
			name: "import-importlib",
			src:  "import importlib\n",
			want: []string{"importlib"},
		},
		{
			name: "import-importlib-submodule",
			src:  "import importlib.util\n",
			want: []string{"importlib"},
		},
		{
			name: "from-importlib",
			src:  "from importlib import import_module\n",
			want: []string{"importlib"},
		},
		{
			name: "dunder-import-call",
			src:  "mod = __import__('foo')\n",
			want: []string{"__import__"},
		},
		{
			name: "pytest-plugins-assign",
			src:  "pytest_plugins = ['my_plugin']\n",
			want: []string{"pytest_plugins"},
		},
		{
			name: "pytest-plugins-annassign",
			src:  "pytest_plugins: list[str] = ['my_plugin']\n",
			want: []string{"pytest_plugins"},
		},
		{
			name: "exec-and-eval",
			src:  "exec('import os')\neval('1+1')\n",
			want: []string{"eval", "exec"},
		},
		{
			name: "method-call-named-exec-is-not-builtin-exec",
			src:  "cursor.execute('SELECT 1')\nobj.eval('x')\n",
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, prob := ParseSource([]byte(tc.src))
			if prob != nil {
				t.Fatalf("parse failed: %v", prob)
			}
			got := DetectDynamicImportRisks(tree)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
