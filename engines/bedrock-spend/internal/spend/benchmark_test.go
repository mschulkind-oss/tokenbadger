package spend

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func benchmarkFixture(b *testing.B, scale int) (*Engine, SourceConfig, string, string) {
	b.Helper()
	e, cfg, repo, db := testEngine(b, 8)
	dir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	for file := 0; file < 128; file++ {
		rows := []map[string]any{testHeader(fmt.Sprintf("s%d", file), "/workspace", "")}
		for n := 0; n < 20*scale; n++ {
			rows = append(rows, testPi(fmt.Sprintf("r%d-%d", file, n), 2))
		}
		writeRows(b, filepath.Join(dir, fmt.Sprintf("%03d.jsonl", file)), rows...)
	}
	begin := time.Now()
	s := mustUpdate(b, e, cfg)
	mustReport(b, e, ReportQuery{})
	b.Logf("cold page-cache-warm synthetic scale=%d obs=%d bytes=%d update+report=%s", scale, s.ObservationsDecoded, s.BytesRead, time.Since(begin))
	return e, cfg, filepath.Join(dir, "000.jsonl"), db
}
func BenchmarkWarmPoll(b *testing.B) {
	for _, scale := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("%dx", scale), func(b *testing.B) {
			e, cfg, _, _ := benchmarkFixture(b, scale)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				assertNoop(b, mustUpdate(b, e, cfg))
				mustReport(b, e, ReportQuery{})
			}
			b.ReportMetric(0, "source-opens/op")
			b.ReportMetric(0, "fact-decodes/op")
			b.ReportMetric(0, "reprices/op")
		})
	}
}
func BenchmarkFreshProcessAPI(b *testing.B) {
	for _, scale := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("%dx", scale), func(b *testing.B) {
			e, cfg, _, db := benchmarkFixture(b, scale)
			e.Close()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				engine, err := Open(testContext, db, Options{8})
				if err != nil {
					b.Fatal(err)
				}
				assertNoop(b, mustUpdate(b, engine, cfg))
				mustReport(b, engine, ReportQuery{})
				engine.Close()
			}
			b.ReportMetric(0, "source-opens/op")
			b.ReportMetric(0, "fact-decodes/op")
		})
	}
}
func BenchmarkOneAppend(b *testing.B) {
	e, cfg, p, _ := benchmarkFixture(b, 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		appendRow(b, p, testPi(fmt.Sprintf("append%d", i), 1))
		s := mustUpdate(b, e, cfg)
		if s.FilesOpened != 1 || s.RequestsReselected != 1 || s.RequestsRepriced != 1 || s.ObservationsDecoded != 1 {
			b.Fatalf("append wasn't bounded: %+v", s)
		}
		mustReport(b, e, ReportQuery{})
	}
	b.ReportMetric(1, "source-opens/op")
	b.ReportMetric(1, "fact-decodes/op")
	b.ReportMetric(1, "reprices/op")
}
func BenchmarkSmallRewrite(b *testing.B) {
	e, cfg, p, _ := benchmarkFixture(b, 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		writeRows(b, p, testHeader("s0", "/workspace", ""), testPi("rewrite", i+1))
		mustUpdate(b, e, cfg)
		mustReport(b, e, ReportQuery{})
	}
}
func BenchmarkNewNestedDirectory(b *testing.B) {
	e, cfg, p, _ := benchmarkFixture(b, 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		writeRows(b, filepath.Join(filepath.Dir(p), fmt.Sprintf("new%d/sub/a.jsonl", i)), testHeader(fmt.Sprintf("new%d", i), "/workspace", ""), testPi(fmt.Sprintf("new%d", i), 1))
		s := mustUpdate(b, e, cfg)
		if s.FilesOpened != 1 || s.RequestsReselected != 1 {
			b.Fatalf("new directory wasn't bounded: %+v", s)
		}
		mustReport(b, e, ReportQuery{})
	}
}
func BenchmarkStaleRestore(b *testing.B) {
	e, cfg, p, _ := benchmarkFixture(b, 1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := os.Rename(p, p+".old"); err != nil {
			b.Fatal(err)
		}
		mustUpdate(b, e, cfg)
		mustReport(b, e, ReportQuery{})
		if err := os.Rename(p+".old", p); err != nil {
			b.Fatal(err)
		}
		mustUpdate(b, e, cfg)
		mustReport(b, e, ReportQuery{})
	}
}

// Real inventory benchmarks are opt-in and metadata-only after setup. Any live
// append fails the no-op assertion rather than being mislabeled unchanged.
func BenchmarkRealNoop(b *testing.B) {
	db, root := os.Getenv("BEDROCK_SPEND_BENCH_DATABASE"), os.Getenv("BEDROCK_SPEND_BENCH_ROOT")
	if db == "" || root == "" {
		b.Skip("set explicit benchmark DB and approved root")
	}
	e, err := Open(testContext, db, Options{16})
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	cfg := SourceConfig{WorkspaceRoots: []string{root}}
	mustUpdate(b, e, cfg)
	mustReport(b, e, ReportQuery{})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		assertNoop(b, mustUpdate(b, e, cfg))
		mustReport(b, e, ReportQuery{})
	}
	b.ReportMetric(0, "source-opens/op")
	b.ReportMetric(0, "fact-decodes/op")
	b.ReportMetric(0, "reprices/op")
}
