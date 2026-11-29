package registry

import (
	"errors"
	"slices"
	"testing"

	"github.com/Fakaka/internal/constants"
	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
)

// 注册表是新增上游的唯一开关：漏注册就会在管理端「测试连接」时直接报错，
// 不会静默走到默认分支。
func TestDefaultRegistryCoversSupportedProtocols(t *testing.T) {
	got := Protocols()
	for _, want := range []string{constants.ConnectionProtocolDujiaoNext, constants.ConnectionProtocolKFKShop} {
		if !slices.Contains(got, want) {
			t.Fatalf("protocol %q not registered, got %v", want, got)
		}
	}
}

func TestNewAdapterRejectsUnknownProtocol(t *testing.T) {
	_, err := NewAdapter(&siteconnectiondomain.Connection{Protocol: "no-such-protocol"}, t.TempDir())
	if !errors.Is(err, ErrUnsupportedProtocol) {
		t.Fatalf("expected ErrUnsupportedProtocol, got %v", err)
	}
}

func TestNewAdapterBuildsEachProtocol(t *testing.T) {
	for _, protocol := range Protocols() {
		adapter, err := NewAdapter(&siteconnectiondomain.Connection{
			BaseURL:   "https://example.com",
			ApiKey:    "key",
			ApiSecret: "secret",
			Protocol:  protocol,
		}, t.TempDir())
		if err != nil {
			t.Fatalf("protocol %q: %v", protocol, err)
		}
		if adapter == nil {
			t.Fatalf("protocol %q returned nil adapter", protocol)
		}
	}
}
