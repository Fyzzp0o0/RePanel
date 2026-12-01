package handler

import "testing"

func TestAgentVersionFromTag(t *testing.T) {
	cases := map[string]struct {
		tag     string
		version string
		ok      bool
	}{
		"normal":    {"agent-v1.0.0", "1.0.0", true},
		"minor":     {"agent-v1.2", "1.2", true},
		"spaces":    {" agent-v2.3.4 ", "2.3.4", true},
		"panel tag": {"3.15.0", "", false},
		"junk":      {"agent-v", "", false},
		"prefix":    {"v1.0.0", "", false},
	}
	for name, tc := range cases {
		v, ok := agentVersionFromTag(tc.tag)
		if ok != tc.ok || v != tc.version {
			t.Fatalf("%s: agentVersionFromTag(%q) = (%q,%v), want (%q,%v)",
				name, tc.tag, v, ok, tc.version, tc.ok)
		}
	}
}

func TestResolveLatestAgentReleasePicksNewest(t *testing.T) {
	// 不触网的纯逻辑部分已由 agentVersionFromTag 覆盖;
	// 这里验证 compareReleaseVersions 对 agent 线版本排序正确。
	if compareReleaseVersions("1.0.0", "1.0.1") >= 0 {
		t.Fatal("1.0.0 must be older than 1.0.1")
	}
	if compareReleaseVersions("1.9.9", "1.10.0") >= 0 {
		t.Fatal("1.9.9 must be older than 1.10.0 (numeric compare, not string)")
	}
	if compareReleaseVersions("1.0.0", "1.0.0") != 0 {
		t.Fatal("equal versions must compare equal")
	}
}
