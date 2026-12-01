package jira_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

func createEnv(t *testing.T) *pickerEnv {
	e := newPickerEnv(t)
	e.fake.addProject(&fakeProject{
		id: "10100", key: "PROJ", name: "Projeto Principal",
		types: []fakeType{
			{id: "1", name: "Tarefa", fields: standardFields()},
			{id: "2", name: "Bug", fields: standardFields()},
			{id: "5", name: "Subtarefa", subtask: true, fields: standardFields()},
		},
		creators: []string{"acc-ana"}, assigners: []string{"acc-ana"},
	})
	e.fake.addProject(&fakeProject{
		id: "10200", key: "OPS", name: "Operações",
		types:    []fakeType{{id: "1", name: "Tarefa", fields: standardFields()}},
		creators: []string{"acc-ana", "acc-bia"},
	})
	e.fake.addProject(&fakeProject{
		id: "10300", key: "FIN", name: "Financeiro",
		types:    []fakeType{{id: "1", name: "Tarefa", fields: standardFields()}},
		creators: []string{"acc-bia"},
	})
	return e
}

func TestCreatableProjects(t *testing.T) {
	e := createEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	ctx := context.Background()

	// Só os projetos onde a pessoa pode criar, e sem tipos de subtarefa.
	got, err := e.svc.CreatableProjects(ctx, ana, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Key != "OPS" || got[1].Key != "PROJ" {
		t.Fatalf("projetos = %+v", got)
	}
	if got[1].ID != "10100" || got[1].Name != "Projeto Principal" || len(got[1].IssueTypes) != 2 ||
		got[1].IssueTypes[0] != (jira.IssueType{ID: "1", Name: "Tarefa"}) || got[1].IssueTypes[1].Name != "Bug" {
		t.Errorf("PROJ = %+v", got[1])
	}

	// Filtro pelo nome.
	got, err = e.svc.CreatableProjects(ctx, ana, "  operaç ")
	if err != nil || len(got) != 1 || got[0].Key != "OPS" {
		t.Fatalf("filtro: %+v %v", got, err)
	}

	// Sem conexão com o Jira.
	semJira := e.person("caio@empresa.com", "")
	if _, err := e.svc.CreatableProjects(ctx, semJira, ""); !errors.Is(err, jira.ErrNotConnected) {
		t.Errorf("sem conexão: %v", err)
	}
}

func TestCreateIssue(t *testing.T) {
	e := createEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	ctx := context.Background()

	res, err := e.svc.CreateIssue(ctx, ana, jira.NewIssue{
		ProjectKey: " proj ", IssueTypeID: "2", Summary: "  Corrigir exportação  ",
		Description: "Linha um\r\n\r\nLinha dois  ", AssignToMe: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	is := res.Issue
	if !res.Assigned || is.Key != "PROJ-1" || is.Summary != "Corrigir exportação" || is.ProjectKey != "PROJ" ||
		is.StatusCategory != "new" || is.Status != "A fazer" || is.URL != siteURL+"/browse/PROJ-1" {
		t.Fatalf("criada = %+v", res)
	}
	if fi := e.fake.issueByKey("PROJ-1"); fi == nil || fi.assignee != "acc-ana" {
		t.Errorf("no Jira: %+v", fi)
	}

	// O que foi mandado: projeto pela chave, tipo pelo id, descrição em ADF
	// (um parágrafo por linha não vazia) e a própria conta como responsável.
	body := e.fake.lastCreated()
	if body["summary"] != "Corrigir exportação" ||
		body["project"].(map[string]any)["key"] != "PROJ" ||
		body["issuetype"].(map[string]any)["id"] != "2" ||
		body["assignee"].(map[string]any)["accountId"] != "acc-ana" {
		t.Errorf("corpo = %v", body)
	}
	desc := body["description"].(map[string]any)
	paras := desc["content"].([]any)
	if desc["type"] != "doc" || len(paras) != 2 ||
		paras[1].(map[string]any)["content"].([]any)[0].(map[string]any)["text"] != "Linha dois" {
		t.Errorf("descrição = %v", desc)
	}

	// Ficou na cópia local, para o timer e os lançamentos.
	row, err := db.New(e.pool).GetJiraIssueByKey(ctx, db.GetJiraIssueByKeyParams{OrganizationID: e.org, Key: "PROJ-1"})
	if err != nil || row.JiraIssueID != is.ID || row.Summary != "Corrigir exportação" {
		t.Errorf("cópia local: %+v %v", row, err)
	}

	// Sem "atribuir a mim", nada de responsável.
	res, err = e.svc.CreateIssue(ctx, ana, jira.NewIssue{ProjectKey: "PROJ", IssueTypeID: "1", Summary: "Sem dono"})
	if err != nil || res.Assigned || res.Issue.Key != "PROJ-2" {
		t.Fatalf("sem atribuir: %+v %v", res, err)
	}
	if _, ok := e.fake.lastCreated()["assignee"]; ok {
		t.Error("mandou assignee sem pedir")
	}
	if _, ok := e.fake.lastCreated()["description"]; ok {
		t.Error("mandou descrição vazia")
	}
}

func TestCreateIssueAssigneeOffScreen(t *testing.T) {
	e := createEnv(t)
	fields := standardFields()
	delete(fields, "assignee")
	delete(fields, "description")
	e.fake.addProject(&fakeProject{
		id: "10400", key: "SUP", name: "Suporte",
		types:    []fakeType{{id: "1", name: "Tarefa", fields: fields}},
		creators: []string{"acc-ana", "acc-bia"}, assigners: []string{"acc-ana"},
	})
	ana := e.person("ana@empresa.com", "acc-ana")
	bia := e.person("bia@empresa.com", "acc-bia")
	ctx := context.Background()

	// Responsável fora da tela: cria sem ele e atribui depois. A descrição,
	// também fora da tela, não vai (o Jira recusaria).
	res, err := e.svc.CreateIssue(ctx, ana, jira.NewIssue{ProjectKey: "SUP", IssueTypeID: "1", Summary: "Atender", Description: "x", AssignToMe: true})
	if err != nil || !res.Assigned {
		t.Fatalf("%+v %v", res, err)
	}
	if fi := e.fake.issueByKey(res.Issue.Key); fi.assignee != "acc-ana" {
		t.Errorf("responsável = %q", fi.assignee)
	}

	// Sem permissão de atribuir: a issue é criada do mesmo jeito, sem dono.
	res, err = e.svc.CreateIssue(ctx, bia, jira.NewIssue{ProjectKey: "SUP", IssueTypeID: "1", Summary: "Atender 2", AssignToMe: true})
	if err != nil || res.Assigned || res.Issue.Key != "SUP-2" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestCreateIssueBlocked(t *testing.T) {
	e := createEnv(t)
	fields := standardFields()
	fields["customfield_10050"] = true // obrigatório, sem valor padrão
	fields["customfield_10060"] = false
	e.fake.addProject(&fakeProject{
		id: "10500", key: "CLI", name: "Clientes",
		types:    []fakeType{{id: "1", name: "Tarefa", fields: fields}},
		creators: []string{"acc-ana"},
	})
	ana := e.person("ana@empresa.com", "acc-ana")
	ctx := context.Background()

	// Campo customizado obrigatório: não cria e devolve o link do Jira.
	_, err := e.svc.CreateIssue(ctx, ana, jira.NewIssue{ProjectKey: "CLI", IssueTypeID: "1", Summary: "Proposta & preço"})
	var missing *jira.MissingFieldsError
	if !errors.As(err, &missing) {
		t.Fatalf("erro = %v", err)
	}
	if len(missing.Fields) != 1 || missing.Fields[0] != "Campo customfield_10050" {
		t.Errorf("campos = %v", missing.Fields)
	}
	u, _ := url.Parse(missing.CreateURL)
	if !strings.HasPrefix(missing.CreateURL, siteURL+"/secure/CreateIssueDetails!init.jspa?") ||
		u.Query().Get("pid") != "10500" || u.Query().Get("issuetype") != "1" || u.Query().Get("summary") != "Proposta & preço" {
		t.Errorf("link = %s", missing.CreateURL)
	}
	if e.fake.lastCreated() != nil {
		t.Error("chamou POST /issue")
	}

	// Projeto onde a pessoa não pode criar, ou tipo que não existe.
	for _, n := range []jira.NewIssue{
		{ProjectKey: "FIN", IssueTypeID: "1", Summary: "x"},
		{ProjectKey: "PROJ", IssueTypeID: "99", Summary: "x"},
		{ProjectKey: "NADA", IssueTypeID: "1", Summary: "x"},
	} {
		if _, err := e.svc.CreateIssue(ctx, ana, n); !errors.Is(err, jira.ErrProjectNotFound) {
			t.Errorf("%+v: %v", n, err)
		}
	}
}

func TestCreateIssueRejected(t *testing.T) {
	e := createEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")

	// A tela diz que dá, mas o Jira recusa (por exemplo, resumo só com
	// espaços em outra validação): a mensagem dele volta para a pessoa.
	_, err := e.svc.CreateIssue(context.Background(), ana, jira.NewIssue{ProjectKey: "PROJ", IssueTypeID: "1", Summary: "   "})
	var rej *jira.RejectedError
	if !errors.As(err, &rej) || len(rej.Messages) != 1 || !strings.Contains(rej.Messages[0], "resumo") {
		t.Fatalf("erro = %v", err)
	}
}
