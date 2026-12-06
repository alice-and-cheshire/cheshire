package yevil

import (
	"os"
	"strings"
	"testing"
)

// Signatures recovered with the disassembler and checked by live probe calls
// (2026-11-29); the canonical form is the pointer table in shim.c. The test
// guards them against accidental edits: a different result type or argument
// order on armhf would silently read garbage from the registers.
func TestReversedSignaturesPinned(t *testing.T) {
	src, err := os.ReadFile("shim.c")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		// the score comes back in s0: float, not int and not double
		"typedef float (*t_sp_ca_score)(spotter *, const char *, const char *, size_t, spotter_error **);",
		"typedef int (*t_mc_ca_count)(spotter_multi_conf *, spotter_error **);",
		"typedef const char *(*t_mc_ca_name)(spotter_multi_conf *, int, spotter_error **);",
		`dlsym(h, "spotter_get_local_counteractivation_score")`,
		// communication mode: (vqe, int) → YandexVqeC_Error*, like the other VQE calls
		"typedef YandexVqeC_Error *(*t_vqe_comm_mode)(YandexVqeC *, int);",
		`dlsym(h, "YandexVqeC_SetCommunicationMode")`,
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("shim.c: missing %q", want)
		}
	}
}
