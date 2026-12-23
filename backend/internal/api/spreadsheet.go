package api

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/spreadsheet"
)

// maxTemplateBytes é o tamanho do modelo. O nginx do frontend aceita um pouco
// mais (client_max_body_size), para a mensagem de erro ser a nossa.
const maxTemplateBytes = 4 << 20

var (
	errNoTemplate = newEntryError(http.StatusNotFound, "not_found", "envie primeiro o modelo da sua planilha de horas")

	projectKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
)

// spreadsheetError é o asEntryError que também entende os problemas do modelo.
func spreadsheetError(err error) (*entryError, Error, bool) {
	var bad *spreadsheet.TemplateError
	if errors.As(err, &bad) {
		err = newEntryError(http.StatusBadRequest, "invalid_template", "%s", bad.Error())
	}
	return asEntryError(err)
}

// GetSpreadsheet devolve o modelo da pessoa e de onde vêm as horas dela.
func (s *Server) GetSpreadsheet(ctx context.Context, _ GetSpreadsheetRequestObject) (GetSpreadsheetResponseObject, error) {
	out, err := s.spreadsheetState(ctx)
	if err != nil {
		if e, body, ok := asEntryError(err); ok && e.status == http.StatusUnauthorized {
			return GetSpreadsheet401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		}
		return nil, err
	}
	return GetSpreadsheet200JSONResponse(out), nil
}

// PutSpreadsheetTemplate confere e guarda o modelo.
func (s *Server) PutSpreadsheetTemplate(ctx context.Context, req PutSpreadsheetTemplateRequestObject) (PutSpreadsheetTemplateResponseObject, error) {
	err := s.putTemplate(ctx, req.Params.FileName, req.Body)
	var out Spreadsheet
	if err == nil {
		out, err = s.spreadsheetState(ctx)
	}
	if err != nil {
		e, body, ok := spreadsheetError(err)
		if !ok {
			return nil, err
		}
		if e.status == http.StatusUnauthorized {
			return PutSpreadsheetTemplate401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		}
		return PutSpreadsheetTemplate400JSONResponse(body), nil
	}
	return PutSpreadsheetTemplate200JSONResponse(out), nil
}

// DeleteSpreadsheetTemplate apaga o modelo. As ligações ficam para o próximo.
func (s *Server) DeleteSpreadsheetTemplate(ctx context.Context, _ DeleteSpreadsheetTemplateRequestObject) (DeleteSpreadsheetTemplateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return DeleteSpreadsheetTemplate401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	if err := q.DeleteSpreadsheetTemplate(ctx, p.UserID); err != nil {
		return nil, err
	}
	return DeleteSpreadsheetTemplate204Response{}, nil
}

// PutSpreadsheetLink liga uma origem das horas a um projeto da planilha.
func (s *Server) PutSpreadsheetLink(ctx context.Context, req PutSpreadsheetLinkRequestObject) (PutSpreadsheetLinkResponseObject, error) {
	if err := s.putLink(ctx, *req.Body); err != nil {
		e, body, ok := spreadsheetError(err)
		if !ok {
			return nil, err
		}
		switch e.status {
		case http.StatusUnauthorized:
			return PutSpreadsheetLink401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusNotFound:
			return PutSpreadsheetLink404JSONResponse{NotFoundJSONResponse(body)}, nil
		}
		return PutSpreadsheetLink400JSONResponse{BadRequestJSONResponse(body)}, nil
	}
	return PutSpreadsheetLink204Response{}, nil
}

// ExportSpreadsheet devolve o modelo preenchido.
func (s *Server) ExportSpreadsheet(ctx context.Context, req ExportSpreadsheetRequestObject) (ExportSpreadsheetResponseObject, error) {
	name, data, err := s.fillSpreadsheet(ctx, req.Params.Month)
	if err != nil {
		e, body, ok := spreadsheetError(err)
		if !ok {
			return nil, err
		}
		switch e.status {
		case http.StatusUnauthorized:
			return ExportSpreadsheet401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusNotFound:
			return ExportSpreadsheet404JSONResponse{NotFoundJSONResponse(body)}, nil
		}
		return ExportSpreadsheet400JSONResponse{BadRequestJSONResponse(body)}, nil
	}
	return ExportSpreadsheet200ApplicationvndOpenxmlformatsOfficedocumentSpreadsheetmlSheetResponse{
		Body:          bytes.NewReader(data),
		ContentLength: int64(len(data)),
		Headers: ExportSpreadsheet200ResponseHeaders{
			ContentDisposition: mime.FormatMediaType("attachment", map[string]string{"filename": name}),
		},
	}, nil
}

// ---------- modelo ----------

func (s *Server) putTemplate(ctx context.Context, fileName string, body io.Reader) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, maxTemplateBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxTemplateBytes {
		return newEntryError(http.StatusBadRequest, "invalid_template", "o arquivo passa de %d MB", maxTemplateBytes>>20)
	}
	if _, err := spreadsheet.Open(data); err != nil {
		return err
	}
	q, err := s.queries()
	if err != nil {
		return err
	}
	return q.PutSpreadsheetTemplate(ctx, db.PutSpreadsheetTemplateParams{
		UserID:         p.UserID,
		OrganizationID: p.OrganizationID,
		FileName:       cleanFileName(fileName),
		Content:        data,
	})
}

// cleanFileName deixa só o nome do arquivo, com a extensão .xlsx.
func cleanFileName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if n := len(name) - len(".xlsx"); n >= 0 && strings.EqualFold(name[n:], ".xlsx") {
		name = name[:n]
	}
	if name = strings.Trim(name, " ./"); name == "" {
		name = "planilha-de-horas"
	}
	return name + ".xlsx"
}

func (s *Server) putLink(ctx context.Context, body SpreadsheetLink) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	q, err := s.queries()
	if err != nil {
		return err
	}
	ref := strings.TrimSpace(body.Ref)
	switch body.Kind {
	case SpreadsheetLinkKindProject:
		if ref = strings.ToUpper(ref); !projectKeyPattern.MatchString(ref) {
			return invalid("a chave do projeto do Jira é inválida")
		}
	case SpreadsheetLinkKindIssue:
		if ref = strings.ToUpper(ref); !issueKeyPattern.MatchString(ref) {
			return invalid("a chave da issue é inválida")
		}
	case SpreadsheetLinkKindActivity:
		id, err := uuid.Parse(ref)
		if err != nil {
			return invalid("a atividade é inválida")
		}
		if _, err := q.GetActivity(ctx, db.GetActivityParams{OrganizationID: p.OrganizationID, ID: id}); err != nil {
			if isNotFound(err) {
				return newEntryError(http.StatusNotFound, "not_found", "atividade não encontrada")
			}
			return err
		}
		ref = id.String()
	default:
		return invalid("kind precisa ser project, issue ou activity")
	}

	if body.Project == nil {
		return q.DeleteSpreadsheetLink(ctx, db.DeleteSpreadsheetLinkParams{UserID: p.UserID, Kind: string(body.Kind), Ref: ref})
	}
	row, err := q.GetSpreadsheetTemplate(ctx, p.UserID)
	if isNotFound(err) {
		return errNoTemplate
	}
	if err != nil {
		return err
	}
	t, err := spreadsheet.Open(row.Content)
	if err != nil {
		return err
	}
	name, ok := newProjectNames(t.Projects()).find(*body.Project)
	if !ok {
		return invalid("o modelo não tem o projeto %q", *body.Project)
	}
	return q.PutSpreadsheetLink(ctx, db.PutSpreadsheetLinkParams{
		UserID: p.UserID, Kind: string(body.Kind), Ref: ref, ProjectName: name,
	})
}

// ---------- horas ----------

// personSheet é o modelo da pessoa com as horas dela já ligadas aos projetos.
type personSheet struct {
	row      db.SpreadsheetTemplate
	template *spreadsheet.Template
	months   []spreadsheet.MonthInfo
	sources  []*sheetSource
	links    map[linkKey]string
	rows     map[spreadsheet.Month]map[int][]spreadsheet.Row
}

// sheetSource é uma issue ou atividade com horas nos meses do modelo.
type sheetSource struct {
	entry   db.ListSpreadsheetEntriesRow
	project string
	via     SpreadsheetSourceVia
	minutes map[spreadsheet.Month]int
}

// loadSpreadsheet abre o modelo e monta as linhas dos meses dele. Sem modelo
// devolve errNoTemplate.
func (s *Server) loadSpreadsheet(ctx context.Context) (*personSheet, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	out := &personSheet{}
	if out.row, err = q.GetSpreadsheetTemplate(ctx, p.UserID); err != nil {
		if isNotFound(err) {
			return nil, errNoTemplate
		}
		return nil, err
	}
	if out.template, err = spreadsheet.Open(out.row.Content); err != nil {
		return nil, err
	}
	out.months = out.template.Months()

	person, err := q.GetUserWithOrganization(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(person.Timezone)
	if err != nil {
		return nil, err
	}
	links, err := q.ListSpreadsheetLinks(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	byFirst := func(a, b spreadsheet.MonthInfo) int {
		return a.Month.First(loc).Compare(b.Month.First(loc))
	}
	first := slices.MinFunc(out.months, byFirst).Month.First(loc)
	last := slices.MaxFunc(out.months, byFirst).Month.Next().First(loc)
	entries, err := q.ListSpreadsheetEntries(ctx, db.ListSpreadsheetEntriesParams{
		UserID: p.UserID, RangeStart: first, RangeEnd: last,
	})
	if err != nil {
		return nil, err
	}

	resolve := newProjectResolver(out.template.Projects(), links)
	out.links = resolve.links
	sources := map[string]*sheetSource{}
	list := make([]spreadsheet.Entry, 0, len(entries))
	for _, e := range entries {
		key := sourceKey(e)
		src := sources[key]
		if src == nil {
			src = &sheetSource{entry: e, minutes: map[spreadsheet.Month]int{}}
			src.project, src.via = resolve.project(e)
			sources[key] = src
			out.sources = append(out.sources, src)
		}
		list = append(list, spreadsheet.Entry{Start: e.StartedAt, End: e.EndedAt, Project: src.project, Text: entryText(e)})

		start := e.StartedAt.Round(time.Minute)
		if start.Before(first) {
			start = first
		}
		if n := int(e.EndedAt.Round(time.Minute).Sub(start) / time.Minute); n > 0 {
			src.minutes[spreadsheet.MonthOf(start.In(loc))] += n
		}
	}
	slices.SortFunc(out.sources, func(a, b *sheetSource) int {
		return cmp.Or(
			// Atividades internas por último.
			cmp.Compare(len(deref(b.entry.IssueKey)), 0)-cmp.Compare(len(deref(a.entry.IssueKey)), 0),
			strings.Compare(deref(a.entry.ProjectKey), deref(b.entry.ProjectKey)),
			strings.Compare(deref(a.entry.ActivityName), deref(b.entry.ActivityName)),
			// ABC-9 antes de ABC-10.
			cmp.Compare(len(deref(a.entry.IssueKey)), len(deref(b.entry.IssueKey))),
			strings.Compare(deref(a.entry.IssueKey), deref(b.entry.IssueKey)),
		)
	})
	out.rows = spreadsheet.BuildRows(list, loc, first)
	return out, nil
}

func (s *Server) spreadsheetState(ctx context.Context) (Spreadsheet, error) {
	out := Spreadsheet{Months: []SpreadsheetMonth{}, Projects: []SpreadsheetProject{}, Sources: []SpreadsheetSource{}, Links: []SpreadsheetLink{}}
	sheet, err := s.loadSpreadsheet(ctx)
	if errors.Is(err, errNoTemplate) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Template = &SpreadsheetTemplate{FileName: sheet.row.FileName, UploadedAt: sheet.row.UploadedAt}
	for _, m := range sheet.months {
		total := 0
		for _, rows := range sheet.rows[m.Month] {
			for _, r := range rows {
				total += r.Minutes()
			}
		}
		out.Months = append(out.Months, SpreadsheetMonth{
			Month: m.Month.String(), Sheet: m.Sheet, SystemMinutes: total, TemplateMinutes: m.Minutes,
		})
	}
	for _, p := range sheet.template.Projects() {
		out.Projects = append(out.Projects, SpreadsheetProject{Name: p.Name, InPanel: p.InPanel})
	}
	for _, src := range sheet.sources {
		item := SpreadsheetSource{Minutes: []SpreadsheetSourceMinutes{}}
		for _, m := range sheet.months {
			if n := src.minutes[m.Month]; n > 0 {
				item.Minutes = append(item.Minutes, SpreadsheetSourceMinutes{Month: m.Month.String(), Minutes: n})
			}
		}
		if len(item.Minutes) == 0 {
			continue
		}
		e := src.entry
		if e.IssueKey != nil {
			item.Issue = &SpreadsheetSourceIssue{
				Key: *e.IssueKey, Summary: deref(e.IssueSummary),
				ProjectKey: deref(e.ProjectKey), ProjectName: deref(e.ProjectName),
			}
		} else if e.ActivityID != nil {
			item.Activity = &TimeEntryActivity{Id: *e.ActivityID, Name: deref(e.ActivityName)}
		}
		if src.project != "" {
			item.Project, item.Via = &src.project, &src.via
		}
		out.Sources = append(out.Sources, item)
	}
	for key, project := range sheet.links {
		out.Links = append(out.Links, SpreadsheetLink{Kind: SpreadsheetLinkKind(key.kind), Ref: key.ref, Project: &project})
	}
	slices.SortFunc(out.Links, func(a, b SpreadsheetLink) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), strings.Compare(a.Ref, b.Ref))
	})
	return out, nil
}

func (s *Server) fillSpreadsheet(ctx context.Context, months []string) (string, []byte, error) {
	sheet, err := s.loadSpreadsheet(ctx)
	if err != nil {
		return "", nil, err
	}
	for i, raw := range months {
		month, ok := spreadsheet.ParseMonth(raw)
		if !ok || !slices.ContainsFunc(sheet.months, func(m spreadsheet.MonthInfo) bool { return m.Month == month }) {
			return "", nil, invalid("o modelo não tem o mês %s", raw)
		}
		if slices.Contains(months[:i], raw) {
			continue
		}
		if err := sheet.template.Fill(month, sheet.rows[month]); err != nil {
			return "", nil, err
		}
	}
	data, err := sheet.template.Bytes()
	return sheet.row.FileName, data, err
}

// sourceKey identifica a issue ou a atividade do lançamento.
func sourceKey(e db.ListSpreadsheetEntriesRow) string {
	if e.IssueKey != nil {
		return *e.IssueKey
	}
	if e.ActivityID != nil {
		return e.ActivityID.String()
	}
	return ""
}

// entryText é o que vai para a observação: a descrição do lançamento (ou o
// título da issue, ou o nome da atividade) e a chave da issue.
func entryText(e db.ListSpreadsheetEntriesRow) string {
	text := strings.Join(strings.Fields(e.Description), " ")
	if e.IssueKey == nil {
		return cmp.Or(text, deref(e.ActivityName))
	}
	text = cmp.Or(text, deref(e.IssueSummary))
	if text == "" || strings.Contains(strings.ToUpper(text), *e.IssueKey) {
		return cmp.Or(text, *e.IssueKey)
	}
	return strings.TrimRight(text, ".; ") + " (card " + *e.IssueKey + ")"
}

// ---------- projetos da planilha ----------

// projectNames acha um projeto do modelo sem ligar para maiúsculas e acentos.
type projectNames map[string]string

func newProjectNames(list []spreadsheet.Project) projectNames {
	out := projectNames{}
	for _, p := range list {
		if key := spreadsheet.Normalize(p.Name); out[key] == "" {
			out[key] = p.Name
		}
	}
	return out
}

func (n projectNames) find(name string) (string, bool) {
	found, ok := n[spreadsheet.Normalize(name)]
	return found, ok
}

type linkKey struct{ kind, ref string }

type projectResolver struct {
	names projectNames
	links map[linkKey]string
}

func newProjectResolver(list []spreadsheet.Project, links []db.SpreadsheetLink) projectResolver {
	r := projectResolver{names: newProjectNames(list), links: map[linkKey]string{}}
	for _, l := range links {
		// Uma ligação para um projeto que saiu do modelo deixa de valer.
		if name, ok := r.names.find(l.ProjectName); ok {
			r.links[linkKey{l.Kind, l.Ref}] = name
		}
	}
	return r
}

// project escolhe o projeto da planilha, do mais específico para o mais geral:
// ligação da issue, ligação do projeto do Jira ou da atividade, e por fim um
// nome igual (épico, projeto do Jira, atividade).
func (r projectResolver) project(e db.ListSpreadsheetEntriesRow) (string, SpreadsheetSourceVia) {
	names := []string{deref(e.ActivityName)}
	if e.IssueKey != nil {
		if name := r.links[linkKey{string(SpreadsheetLinkKindIssue), *e.IssueKey}]; name != "" {
			return name, SpreadsheetSourceViaIssue
		}
		if name := r.links[linkKey{string(SpreadsheetLinkKindProject), deref(e.ProjectKey)}]; name != "" {
			return name, SpreadsheetSourceViaProject
		}
		names = []string{deref(e.EpicSummary), deref(e.ProjectName)}
	} else if e.ActivityID != nil {
		if name := r.links[linkKey{string(SpreadsheetLinkKindActivity), e.ActivityID.String()}]; name != "" {
			return name, SpreadsheetSourceViaActivity
		}
	}
	for _, name := range names {
		if found, ok := r.names.find(name); name != "" && ok {
			return found, SpreadsheetSourceViaName
		}
	}
	return "", ""
}
