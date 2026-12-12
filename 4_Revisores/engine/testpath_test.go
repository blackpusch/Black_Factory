package reviewers

import "testing"

func TestIsTestPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		want bool
	}{
		// Positivos.
		{"x_test.go", true},
		{"pkg/a/b_test.go", true},
		{"app/x_test.py", true},
		{"test_x.py", true},
		{"src/test_api.py", true},
		{"src/a.test.js", true},
		{"src/a.spec.ts", true},
		{"web/b.test.tsx", true},
		{"web/b.spec.jsx", true},
		{"lib/c.test.mjs", true},
		{"lib/c.spec.cjs", true},
		{"pkg/testdata/in.txt", true},
		{"fixtures/a.json", true},
		{"src/fixture/a.go", true},
		{"tests/helpers.go", true},
		{"test/x.go", true},
		{"web/__tests__/a.js", true},
		// Negativos.
		{"contest.go", false},
		{"latest/x.go", false},
		{"testing.go", false},
		{"src/app.go", false},
		{"x.go", false},
		{"test_x.go", false},
		{"src/a.test.go", false},
		{"src/a.spec.rb", false},
		{"x_test.js", false},
		{"pkg/tests", false},
		{"mytests/a.go", false},
		{"Tests/a.go", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsTestPath(c.path); got != c.want {
			t.Errorf("IsTestPath(%q) = %v, esperado %v", c.path, got, c.want)
		}
	}
}
