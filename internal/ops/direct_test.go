package ops

import "testing"

func TestDirectProblem(t *testing.T) {
	step := func(id string, done bool) Step { return Step{ID: id, Done: done} }
	for name, c := range map[string]struct {
		steps []Step
		want  string
		stops bool
	}{
		"not looked yet": {nil, "", false},
		"all well":       {[]Step{step("name", true), step("port", true), step("reverse", true)}, "", false},
		"reverse DNS":    {[]Step{step("name", true), step("port", true), step("reverse", false)}, "reverse", false},
		"name first":     {[]Step{step("name", false), step("port", true), step("reverse", false)}, "name", false},
		"port over all":  {[]Step{step("name", false), step("port", false), step("reverse", false)}, "port", true},
	} {
		p, ok := Direct{Steps: c.steps}.Problem()
		if ok != (c.want != "") || p.ID != c.want || p.StopsMail() != c.stops {
			t.Errorf("%s: %+v, %v", name, p, ok)
		}
	}
}
