//go:build oracleprobe

package oracle

import (
	"context"
	"strings"
	"testing"

	"github.com/mind-vm/go-oracles/oracle/probe"
)

func TestConstructedEntersItsStates(t *testing.T) {
	ft := runFake(t, sumProperty(false))
	if ft.Failed() {
		t.Fatalf("a constructed history that enters its state failed:\n%s", ft.log)
	}
}

func TestConstructedThatMissesItsStateFails(t *testing.T) {
	p := sumProperty(false)
	p.Histories.Constructed["zeros"] = Constructed[sumHistory]{History: sumHistory{0, 0}, Enters: []string{"sum.nonzero"}}
	ft := runFake(t, p)
	log := ft.log.String()
	if !ft.Failed() || !strings.Contains(log, `the history does not enter sum.nonzero, which it names (ORC-015)`) {
		t.Fatalf("want a reach failure for zeros:\n%s", log)
	}
	if !strings.Contains(log, "--- TestFake/sum.running/constructed/one-two failed=false") {
		t.Errorf("one-two should still pass:\n%s", log)
	}
}

func TestUnclaimedProbesAreLogged(t *testing.T) {
	p := sumProperty(false)
	driver := p.Driver
	p.Driver = func(ctx context.Context, h sumHistory, rec *Recorder) {
		driver(ctx, h, rec)
		probe.Hit("sum.stray")
	}
	ft := runFake(t, p)
	if ft.Failed() {
		t.Fatalf("an unclaimed probe failed the property:\n%s", ft.log)
	}
	if !strings.Contains(ft.log.String(), "probes outside States and Measured: [sum.stray]") {
		t.Errorf("unclaimed probe not logged:\n%s", ft.log)
	}
}
