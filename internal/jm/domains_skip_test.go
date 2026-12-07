package jm

import (
	"os"
	"testing"
)

// unsetSkipEnv 让用例跑在「未设置 JM_API_SKIP_DOMAINS」的状态下(即用代码默认表)。
// t.Setenv("JM_API_SKIP_DOMAINS", "") 语义是"设置但为空 = 不排除",与本意不同。
func unsetSkipEnv(t *testing.T) {
	t.Helper()
	prev, ok := os.LookupEnv("JM_API_SKIP_DOMAINS")
	if err := os.Unsetenv("JM_API_SKIP_DOMAINS"); err != nil {
		t.Fatalf("unset env: %v", err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv("JM_API_SKIP_DOMAINS", prev)
			return
		}
		_ = os.Unsetenv("JM_API_SKIP_DOMAINS")
	})
}

func TestExcludeSkippedDomainsRemovesKnownHalfDead(t *testing.T) {
	unsetSkipEnv(t)
	got := excludeSkippedDomains([]string{"www.cdnutc.cc", "www.cdnutc.club", "www.cdngwc.net"})
	want := []string{"www.cdnutc.club", "www.cdngwc.net"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// 上游只剩被排除的域时不能把池剔空,否则所有请求都没有域名可用。
func TestExcludeSkippedDomainsKeepsPoolWhenEveryDomainSkipped(t *testing.T) {
	unsetSkipEnv(t)
	got := excludeSkippedDomains([]string{"www.cdnutc.cc"})
	if len(got) != 1 || got[0] != "www.cdnutc.cc" {
		t.Fatalf("pool must not be emptied, got %v", got)
	}
}

func TestSkipAPIDomainsEnvOverride(t *testing.T) {
	t.Setenv("JM_API_SKIP_DOMAINS", " www.cdngwc.net , ")
	got := excludeSkippedDomains([]string{"www.cdnutc.cc", "www.cdngwc.net"})
	if len(got) != 1 || got[0] != "www.cdnutc.cc" {
		t.Fatalf("env override should only drop cdngwc.net, got %v", got)
	}

	// 空串 = 显式不排除任何域。
	t.Setenv("JM_API_SKIP_DOMAINS", "")
	if got := excludeSkippedDomains([]string{"www.cdnutc.cc"}); len(got) != 1 {
		t.Fatalf("empty env should disable skipping, got %v", got)
	}
}

func TestAPIDomainsStatusExposesSkippedList(t *testing.T) {
	unsetSkipEnv(t)
	domainMu.Lock()
	prevUpdated := domainUpdated
	domainUpdated = nil // 让状态回落到静态池
	domainMu.Unlock()
	t.Cleanup(func() {
		domainMu.Lock()
		domainUpdated = prevUpdated
		domainMu.Unlock()
	})
	t.Setenv("JM_API_DOMAINS", "www.cdnutc.cc,www.cdnutc.club")

	st := APIDomainsStatus()
	if len(st.Skipped) == 0 || st.Skipped[0] != "www.cdnutc.cc" {
		t.Fatalf("status.Skipped should list the known half-dead domain, got %v", st.Skipped)
	}
	if len(st.Active) != 1 || st.Active[0] != "www.cdnutc.club" {
		t.Fatalf("active pool must drop the skipped domain, got %v", st.Active)
	}
}
