package api_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/alveshm/timetrack/backend/internal/api"
)

// Este arquivo tem o nome começando com zz_ porque o go test roda os testes na
// ordem dos arquivos: a conferência precisa vir depois de todos os cenários.

// TestContractCoverage confere que cada resposta que o contrato declara para
// /time-entries e /timer apareceu em algum teste acima (e passou pela validação do
// contrato). Roda por último; com -run parcial, é pulado.
func TestContractCoverage(t *testing.T) {
	coverage.Lock()
	defer coverage.Unlock()
	for _, name := range scenarios {
		if !coverage.tests[name] {
			t.Skipf("%s não rodou nesta execução", name)
		}
	}
	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for path, item := range spec.Paths.Map() {
		if !strings.HasPrefix(path, "/time-entries") && !strings.HasPrefix(path, "/timer") {
			continue
		}
		for _, op := range item.Operations() {
			for status := range op.Responses.Map() {
				// 401 e 403 vêm do middleware, iguais em todas as rotas; um de cada basta.
				if (status == "401" && op.OperationID != "listTimeEntries") ||
					(status == "403" && op.OperationID != "createTimeEntry") {
					continue
				}
				if !coverage.ops[op.OperationID+" "+status] {
					missing = append(missing, op.OperationID+" "+status)
				}
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("respostas do contrato sem teste: %v", missing)
	}
}

var scenarios = []string{
	"TestTimeEntryLifecycle", "TestTimeEntryValidation", "TestTimeEntriesDoNotOverlap",
	"TestPeopleOnlyTouchTheirOwnTimeEntries", "TestTimeEntryIdempotency",
	"TestBulkCreateIsAllOrNothing", "TestApprovedEntriesAndRunningTimer",
	"TestTimerPlayPauseSwitchStop", "TestTimerValidation", "TestTimerIsPerPerson",
	"TestTimerEventsReachEveryTab", "TestForgottenTimer", "TestJiraWorklogStatusAndRetry",
}

// coverage junta, de todos os testes, as respostas vistas por operação.
