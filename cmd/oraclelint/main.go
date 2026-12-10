// Command oraclelint checks oracle properties statically. See package
// github.com/mind-vm/go-oracles/analysis/oraclelint for the rules.
//
//	oraclelint ./...
//	go vet -vettool=$(which oraclelint) ./...
package main

import (
	"golang.org/x/tools/go/analysis/singlechecker"

	"github.com/mind-vm/go-oracles/analysis/oraclelint"
)

func main() { singlechecker.Main(oraclelint.Analyzer) }
