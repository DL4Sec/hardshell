package agent

import "testing"

func TestDistributionRejectsUnsafeTemplates(t *testing.T) {
	for _, tc := range []struct{ name, version, source, binary string }{
		{"../sample", "{version}", "package/main", "main"},
		{"sample", "latest", "package/main", "main"},
		{"sample", "{version}", "package/{unknown}/main", "main"},
		{"sample", "{version}", "package/../main", "main"},
		{"sample", "{version}", "package/main", "../main"},
	} {
		d := Distribution{Packages: []PackageSpec{{tc.name, tc.version}}, Files: []DistributionFile{{tc.source, tc.binary, false}}}
		if err := d.validate(tc.binary); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}
