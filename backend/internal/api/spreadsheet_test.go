package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/spreadsheet"
	"github.com/alveshm/timetrack/backend/internal/spreadsheet/spreadsheettest"
)

const xlsxType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// O contrato diz só que o corpo é um arquivo.
func init() {
	openapi3filter.RegisterBodyDecoder(xlsxType, func(body io.Reader, _ http.Header, _ *openapi3.SchemaRef, _ openapi3filter.EncodingFn) (any, error) {
		b, err := io.ReadAll(body)
		return string(b), err
	})
}

func (p *person) sendTemplate(name string, data []byte) response {
	p.app.t.Helper()
	return p.do(http.MethodPut, "/spreadsheet/template?fileName="+url.QueryEscape(name), data, map[string]string{"Content-Type": xlsxType})
}

func (p *person) spreadsheet() api.Spreadsheet {
	p.app.t.Helper()
	var out api.Spreadsheet
	p.do(http.MethodGet, "/spreadsheet", nil, nil).want(http.StatusOK).decode(&out)
	return out
}

func (p *person) link(kind, ref string, project any) response {
	p.app.t.Helper()
	return p.do(http.MethodPut, "/spreadsheet/links", map[string]any{"kind": kind, "ref": ref, "project": project}, nil)
}

// sourceProjects resume as origens como "PROJ-1=Loja Virtual (issue)".
func sourceProjects(s api.Spreadsheet) []string {
	var out []string
	for _, src := range s.Sources {
		label := ""
		if src.Issue != nil {
			label = src.Issue.Key
		} else if src.Activity != nil {
			label = src.Activity.Name
		}
		if src.Project != nil {
			label += "=" + *src.Project + " (" + string(*src.Via) + ")"
		}
		out = append(out, label)
	}
	return out
}

func monthMinutes(s api.Spreadsheet) map[string][2]int {
	out := map[string][2]int{}
	for _, m := range s.Months {
		out[m.Month] = [2]int{m.SystemMinutes, m.TemplateMinutes}
	}
	return out
}

func TestSpreadsheet(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test") // América/São_Paulo: UTC-3
	org := ana.me.Organization.Id
	a.issue(org, 1, "PROJ-10", "Epic", "")
	a.issue(org, 2, "PROJ-11", "Story", "PROJ-10")
	a.issue(org, 3, "PROJ-9", "Task", "")
	a.issue(org, 4, "OUT-2", "Task", "")
	a.exec(`UPDATE jira_issues SET summary = 'aplicativo movel' WHERE key = 'PROJ-10'`)
	act, err := db.New(a.pool).CreateActivity(context.Background(), db.CreateActivityParams{OrganizationID: org, Name: "Treinamento"})
	if err != nil {
		t.Fatal(err)
	}

	// Sem modelo.
	if s := ana.spreadsheet(); s.Template != nil || len(s.Months)+len(s.Projects)+len(s.Sources) != 0 {
		t.Fatalf("sem modelo veio %+v", s)
	}
	ana.do(http.MethodGet, "/spreadsheet/file.xlsx?month=2026-12", nil, nil).wantError(http.StatusNotFound, "not_found")
	ana.link("project", "PROJ", spreadsheettest.Shop).wantError(http.StatusNotFound, "not_found")

	// Horários locais: 08:00-10:00 e 10:00-12:00, 13:00-14:00, 14:00-15:00, 15:00-15:30.
	first := newEntry("PROJ-9", at(11, 0), at(13, 0))
	first["description"] = "  revisão\ndo carrinho. "
	ana.lanca(first)
	ana.lanca(newEntry("PROJ-11", at(13, 0), at(15, 0)))
	ana.lanca(newEntry("OUT-2", at(16, 0), at(17, 0)))
	ana.lanca(map[string]any{"activityId": act.ID, "startedAt": at(17, 0), "endedAt": at(18, 0)})
	// 22:00 de 30/11 em São Paulo, já 1º/12 em UTC: é de novembro.
	ana.lanca(newEntry("PROJ-9", at(1, 0), at(2, 0)))
	// Excluído, fora dos meses do modelo e timer rodando não contam.
	ana.lanca(newEntry("PROJ-9", at(18, 0), at(19, 0)))
	a.exec(`UPDATE time_entries SET deleted_at = now() WHERE started_at = $1`, at(18, 0))
	ana.lanca(newEntry("PROJ-9", at(12, 0).AddDate(0, -2, 0), at(13, 0).AddDate(0, -2, 0)))
	a.exec(`INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, source) VALUES ($1, $2, '4', $3, 'timer')`, org, ana.me.Id, at(20, 0))

	var s api.Spreadsheet
	ana.sendTemplate(`C:\planilhas\Ana Horas – 2026.XLSX`, spreadsheettest.Template()).want(http.StatusOK).decode(&s)
	if s.Template == nil || s.Template.FileName != "Ana Horas – 2026.xlsx" {
		t.Fatalf("modelo = %+v", s.Template)
	}
	if got := monthMinutes(s); got["2026-11"] != [2]int{60, 480} || got["2026-12"] != [2]int{360, 0} || len(got) != 2 {
		t.Errorf("meses = %v", got)
	}
	if len(s.Projects) != 4 || !s.Projects[0].InPanel || s.Projects[3].InPanel {
		t.Errorf("projetos = %+v", s.Projects)
	}
	// O épico tem o nome de um projeto da planilha.
	want := []string{"OUT-2", "PROJ-9", "PROJ-11=" + spreadsheettest.App + " (name)", "Treinamento"}
	if got := sourceProjects(s); !slices.Equal(got, want) {
		t.Errorf("origens = %q, quero %q", got, want)
	}
	if m := s.Sources[1].Minutes; len(m) != 2 || m[0].Month != "2026-11" || m[0].Minutes != 60 || m[1].Minutes != 120 {
		t.Errorf("minutos de PROJ-9 = %+v", m)
	}

	// Ligações: a da issue vale mais que a do projeto, que vale mais que o nome.
	ana.link("project", "proj", "loja  virtual").want(http.StatusNoContent)
	ana.link("project", "OUT", spreadsheettest.Shop).want(http.StatusNoContent)
	ana.link("issue", "OUT-2", spreadsheettest.Support).want(http.StatusNoContent)
	ana.link("activity", act.ID.String(), spreadsheettest.Infra).want(http.StatusNoContent)
	want = []string{
		"OUT-2=" + spreadsheettest.Support + " (issue)", "PROJ-9=" + spreadsheettest.Shop + " (project)",
		"PROJ-11=" + spreadsheettest.Shop + " (project)", "Treinamento=" + spreadsheettest.Infra + " (activity)",
	}
	if got := sourceProjects(ana.spreadsheet()); !slices.Equal(got, want) {
		t.Errorf("origens = %q, quero %q", got, want)
	}
	ana.link("project", "PROJ", nil).want(http.StatusNoContent)
	s = ana.spreadsheet()
	if got := sourceProjects(s); got[1] != "PROJ-9" || got[2] != "PROJ-11="+spreadsheettest.App+" (name)" {
		t.Errorf("depois de desfazer: %q", got)
	}
	if len(s.Links) != 3 || s.Links[2].Kind != "project" || s.Links[2].Ref != "OUT" || *s.Links[2].Project != spreadsheettest.Shop {
		t.Errorf("ligações = %+v", s.Links)
	}
	ana.link("issue", "PROJ-9", spreadsheettest.Shop).want(http.StatusNoContent)
	for _, bad := range [][3]string{
		{"project", "PROJ", "Não existe"}, {"project", "a b", spreadsheettest.Shop},
		{"issue", "PROJ", spreadsheettest.Shop}, {"activity", "PROJ", spreadsheettest.Shop},
	} {
		ana.link(bad[0], bad[1], bad[2]).wantError(http.StatusBadRequest, "invalid_request")
	}
	ana.link("activity", uuid.NewString(), spreadsheettest.Shop).wantError(http.StatusNotFound, "not_found")

	// Só dezembro: novembro sai como está no modelo.
	file := ana.do(http.MethodGet, "/spreadsheet/file.xlsx?month=2026-12", nil, nil).want(http.StatusOK)
	if _, params, err := mime.ParseMediaType(file.header.Get("Content-Disposition")); err != nil || params["filename"] != "Ana Horas – 2026.xlsx" {
		t.Errorf("Content-Disposition = %q (%v)", file.header.Get("Content-Disposition"), err)
	}
	if got := file.header.Get("Content-Type"); got != xlsxType {
		t.Errorf("Content-Type = %q", got)
	}
	if got := fileMinutes(t, file.body); got["2026-11"] != 480 || got["2026-12"] != 360 {
		t.Errorf("planilha de dezembro = %v", got)
	}
	texts := sharedStrings(t, file.body)
	for _, w := range []string{
		"Manhã: revisão do carrinho (card PROJ-9).", "Manhã: Título PROJ-11.", "Tarde: Título OUT-2.", "Tarde: Treinamento.",
	} {
		if !strings.Contains(texts, ">"+w+"<") {
			t.Errorf("falta a observação %q em %s", w, texts)
		}
	}
	// Os dois meses.
	file = ana.do(http.MethodGet, "/spreadsheet/file.xlsx?month=2026-12&month=2026-11&month=2026-12", nil, nil).want(http.StatusOK)
	if got := fileMinutes(t, file.body); got["2026-11"] != 60 || got["2026-12"] != 360 {
		t.Errorf("planilha dos dois meses = %v", got)
	}
	ana.do(http.MethodGet, "/spreadsheet/file.xlsx?month=2027-01", nil, nil).wantError(http.StatusBadRequest, "invalid_request")

	// Um arquivo que não serve não troca o modelo guardado.
	ana.sendTemplate("x.xlsx", []byte("nome;horas")).wantError(http.StatusBadRequest, "invalid_template")
	ana.sendTemplate("x.xlsx", bytes.Repeat([]byte("x"), 4<<20+1)).wantError(http.StatusBadRequest, "invalid_template")
	if s := ana.spreadsheet(); s.Template.FileName != "Ana Horas – 2026.xlsx" {
		t.Errorf("modelo trocado: %+v", s.Template)
	}

	// Trocar ou apagar o modelo não perde as ligações.
	ana.do(http.MethodDelete, "/spreadsheet/template", nil, nil).want(http.StatusNoContent)
	if s := ana.spreadsheet(); s.Template != nil {
		t.Errorf("modelo não foi apagado: %+v", s.Template)
	}
	ana.sendTemplate("../..", spreadsheettest.Template()).want(http.StatusOK).decode(&s)
	if s.Template.FileName != "planilha-de-horas.xlsx" || sourceProjects(s)[1] != "PROJ-9="+spreadsheettest.Shop+" (issue)" {
		t.Errorf("modelo reenviado: %+v %q", s.Template, sourceProjects(s))
	}
}

// Cada pessoa só vê o próprio modelo, as próprias ligações e as próprias horas,
// mesmo sendo admin.
func TestSpreadsheetIsPersonal(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	bia := a.login("bia@empresa.test")
	org := ana.me.Organization.Id
	a.exec(`UPDATE users SET role = 'admin' WHERE id = $1`, ana.me.Id)
	a.issue(org, 1, "PROJ-1", "Task", "")
	bia.lanca(newEntry("PROJ-1", at(12, 0), at(13, 0)))
	bia.sendTemplate("bia.xlsx", spreadsheettest.Template()).want(http.StatusOK)
	bia.link("project", "PROJ", spreadsheettest.Shop).want(http.StatusNoContent)

	if s := ana.spreadsheet(); s.Template != nil {
		t.Fatalf("ana vê o modelo da bia: %+v", s.Template)
	}
	ana.do(http.MethodGet, "/spreadsheet/file.xlsx?month=2026-12", nil, nil).wantError(http.StatusNotFound, "not_found")

	ana.lanca(newEntry("PROJ-1", at(12, 0), at(14, 0)))
	var s api.Spreadsheet
	ana.sendTemplate("ana.xlsx", spreadsheettest.Template()).want(http.StatusOK).decode(&s)
	if got := sourceProjects(s); !slices.Equal(got, []string{"PROJ-1"}) || monthMinutes(s)["2026-12"][0] != 120 {
		t.Errorf("ana: %q %v", got, monthMinutes(s))
	}
	ana.do(http.MethodDelete, "/spreadsheet/template", nil, nil).want(http.StatusNoContent)
	ana.link("project", "PROJ", nil).want(http.StatusNoContent)
	s = bia.spreadsheet()
	if s.Template == nil || s.Template.FileName != "bia.xlsx" || monthMinutes(s)["2026-12"][0] != 60 ||
		!slices.Equal(sourceProjects(s), []string{"PROJ-1=" + spreadsheettest.Shop + " (project)"}) {
		t.Errorf("bia perdeu algo: %+v %q", s.Template, sourceProjects(s))
	}
}

// fileMinutes lê o total de cada mês da planilha gerada.
func fileMinutes(t *testing.T, data []byte) map[string]int {
	t.Helper()
	tp, err := spreadsheet.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, m := range tp.Months() {
		out[m.Month.String()] = m.Minutes
	}
	return out
}

// sharedStrings devolve o arquivo com os textos das células.
func sharedStrings(t *testing.T, data []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("xl/sharedStrings.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
