package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// 層の検査(ADR 0008 の決定 4)。段 5 で許容リストを空にしたので、違反は 1 つでも落ちる(許容リストは持たない)。

const mod = "github.com/imohiyoko/herdrorchestrator/"

// 入口のパッケージ。import してよい内部パッケージは internal/app/... と下の entryOK だけ。
// internal/agentset は API を呼ぶ外側の層(agent セット)で、tb の入口から使う。
var entries = []string{"internal/tbcli", "internal/webui", "internal/agentset"}

var entryOK = []string{"internal/kernel/env", "internal/kernel/identity", "internal/agentset"}

// herdrctl に入れない依存(imohiyoko/API の gRPC・YAML・契約の生成。ADR 0008 の 2a)。
var forbiddenDeps = []string{
	"google.golang.org/grpc", "google.golang.org/protobuf", "gopkg.in/yaml", "go.yaml.in/yaml", "sigs.k8s.io/yaml",
	"github.com/imohiyoko/API/cli", "github.com/imohiyoko/API/runtime/grpcx", "github.com/imohiyoko/API/manifest/yamlx",
}

func goList(t *testing.T, args ...string) []string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go が無い")
	}
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %v: %v", args, err)
	}
	return strings.Fields(strings.TrimSpace(string(out)))
}

func TestHerdrctlDeps(t *testing.T) {
	for _, p := range goList(t, "-deps", "./cmd/herdrctl") {
		for _, f := range forbiddenDeps {
			if p == f || strings.HasPrefix(p, f+"/") {
				t.Errorf("herdrctl が %s に依存しています(ADR 0008: grpc・protobuf・YAML・cli を入れない)", p)
			}
		}
	}
}

// layerViolations は今の違反(1 行 1 つ。"import <パッケージ> <import 先>" と "sql <ファイル> <数>")。
func layerViolations(t *testing.T) []string {
	var out []string
	lines := goList(t, "-f", "{{.ImportPath}}:{{join .Imports \",\"}}", "./internal/...")
	for _, l := range lines {
		pkg, imps, _ := strings.Cut(l, ":")
		pkg = strings.TrimPrefix(pkg, mod)
		for _, imp := range strings.Split(imps, ",") {
			if !strings.HasPrefix(imp, mod+"internal/") {
				continue
			}
			imp = strings.TrimPrefix(imp, mod)
			switch {
			case slices.Contains(entries, pkg):
				if imp == "internal/app" || strings.HasPrefix(imp, "internal/app/") || slices.Contains(entryOK, imp) {
					continue
				}
				out = append(out, "import "+pkg+" "+imp)
			case pkg == "internal/app" || strings.HasPrefix(pkg, "internal/app/"):
				if slices.Contains(entries, imp) {
					t.Errorf("%s が入口 %s を import しています(ADR 0008: API は入口を import しない)", pkg, imp)
				}
			}
		}
	}
	out = append(out, sqlCounts(t)...)
	sort.Strings(out)
	return out
}

var reSQL = regexp.MustCompile(`\b(SELECT|INSERT|UPDATE|DELETE)\b`)

// sqlCounts は入口のファイル(_test.go を除く)ごとの SQL の数("sql <ファイル> <数>")。
func sqlCounts(t *testing.T) []string {
	var out []string
	for _, e := range entries {
		files, err := filepath.Glob(filepath.Join("..", "..", filepath.FromSlash(e), "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(reSQL.FindAll(b, -1)); n > 0 {
				out = append(out, fmt.Sprintf("sql %s/%s %d", e, filepath.Base(f), n))
			}
		}
	}
	return out
}

func TestLayers(t *testing.T) {
	for _, l := range layerViolations(t) {
		t.Errorf("違反: %s(ADR 0008 の決定 4。入口は internal/app を通し、SQL は API に置く)", l)
	}
}
