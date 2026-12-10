package oraclelint_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/mind-vm/go-oracles/analysis/oraclelint"
)

func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), oraclelint.Analyzer, "example.com/app/orders", "example.com/app/oracles")
}
