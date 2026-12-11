package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// MaxReportRange é o maior intervalo dos relatórios (um ano, com folga para o
// bissexto e o fuso).
const MaxReportRange = 366 * 24 * time.Hour

var errReportForbidden = newEntryError(http.StatusForbidden, "forbidden",
	"você só pode ver as suas horas e as das equipes em que é gestor")

// GetHoursReport devolve o total de horas agrupado.
func (s *Server) GetHoursReport(ctx context.Context, req GetHoursReportRequestObject) (GetHoursReportResponseObject, error) {
	out, err := s.hoursReport(ctx, req.Params)
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusBadRequest:
			return GetHoursReport400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return GetHoursReport401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusForbidden:
			return GetHoursReport403JSONResponse{ForbiddenJSONResponse(body)}, nil
		}
		return nil, err
	}
	return GetHoursReport200JSONResponse(out), nil
}

// ExportHoursReport devolve o mesmo relatório em CSV.
func (s *Server) ExportHoursReport(ctx context.Context, req ExportHoursReportRequestObject) (ExportHoursReportResponseObject, error) {
	out, err := s.hoursReport(ctx, GetHoursReportParams(req.Params))
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusBadRequest:
			return ExportHoursReport400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return ExportHoursReport401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusForbidden:
			return ExportHoursReport403JSONResponse{ForbiddenJSONResponse(body)}, nil
		}
		return nil, err
	}
	data, err := reportCSV(out)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("horas-%s-a-%s.csv", out.From.UTC().Format(time.DateOnly), out.To.UTC().Format(time.DateOnly))
	return ExportHoursReport200TextcsvResponse{
		Body:          bytes.NewReader(data),
		ContentLength: int64(len(data)),
		Headers:       ExportHoursReport200ResponseHeaders{ContentDisposition: `attachment; filename="` + name + `"`},
	}, nil
}

// reportScope diz quem a pessoa enxerga: allUsers para admin, senão a lista.
func (s *Server) reportScope(ctx context.Context, q *db.Queries, p auth.Principal) (ReportScope, []uuid.UUID, error) {
	if p.Role == auth.RoleAdmin {
		return Organization, nil, nil
	}
	ids, err := q.ListReportTeamUserIDs(ctx, db.ListReportTeamUserIDsParams{OrganizationID: p.OrganizationID, UserID: p.UserID})
	if err != nil {
		return "", nil, err
	}
	if len(ids) > 1 {
		return Teams, ids, nil
	}
	return Self, []uuid.UUID{p.UserID}, nil
}

func (s *Server) hoursReport(ctx context.Context, params GetHoursReportParams) (HoursReport, error) {
	p, err := principal(ctx)
	if err != nil {
		return HoursReport{}, err
	}
	from, to := params.From, params.To
	if !from.Before(to) {
		return HoursReport{}, invalid("from precisa ser antes de to")
	}
	if to.Sub(from) > MaxReportRange {
		return HoursReport{}, invalid("o intervalo vai até %d dias", int(MaxReportRange.Hours()/24))
	}
	groupBy := []ReportDimension{ReportDimensionProject}
	if params.GroupBy != nil {
		groupBy = *params.GroupBy
	}
	if err := checkGroupBy(groupBy); err != nil {
		return HoursReport{}, err
	}
	projectKey := ""
	if params.ProjectKey != nil {
		projectKey = strings.ToUpper(strings.TrimSpace(*params.ProjectKey))
	}

	conn, ok := s.db.(db.DBTX)
	if !ok {
		return HoursReport{}, errors.New("relatórios precisam de um banco com queries")
	}
	q := db.New(conn)
	scope, visible, err := s.reportScope(ctx, q, p)
	if err != nil {
		return HoursReport{}, err
	}

	arg := db.ReportHoursParams{
		OrganizationID: p.OrganizationID,
		ProjectKey:     projectKey,
		RangeStart:     from,
		RangeEnd:       to,
		AllUsers:       scope == Organization,
		UserIds:        visible,
	}
	if params.UserId != nil && len(*params.UserId) > 0 {
		wanted := *params.UserId
		if scope != Organization {
			for _, id := range wanted {
				if !slices.Contains(visible, id) {
					return HoursReport{}, errReportForbidden
				}
			}
		}
		arg.AllUsers = false
		arg.UserIds = wanted
	}
	if arg.UserIds == nil {
		arg.UserIds = []uuid.UUID{}
	}

	rows, err := q.ReportHours(ctx, arg)
	if err != nil {
		return HoursReport{}, err
	}
	out := HoursReport{From: from, To: to, GroupBy: groupBy, Scope: scope, Rows: rollUp(rows, groupBy)}
	for _, r := range out.Rows {
		out.TotalMinutes += r.Minutes
		out.EntryCount += r.EntryCount
	}
	return out, nil
}

func checkGroupBy(dims []ReportDimension) error {
	if len(dims) == 0 || len(dims) > 4 {
		return invalid("groupBy aceita de 1 a 4 agrupamentos")
	}
	seen := map[ReportDimension]bool{}
	for _, d := range dims {
		switch d {
		case ReportDimensionUser, ReportDimensionProject, ReportDimensionEpic, ReportDimensionIssue:
		default:
			return invalid("groupBy inválido: %q", d)
		}
		if seen[d] {
			return invalid("groupBy repetido: %q", d)
		}
		seen[d] = true
	}
	return nil
}

// rollUp soma as linhas por pessoa e alvo nos agrupamentos pedidos e ordena
// pela ordem de groupBy (nomes em ordem alfabética, sem épico por último,
// atividades internas depois das issues).
func rollUp(rows []db.ReportHoursRow, groupBy []ReportDimension) []HoursReportRow {
	type acc struct {
		row  HoursReportRow
		sort []string
	}
	groups := map[string]*acc{}
	var order []string
	for _, r := range rows {
		var row HoursReportRow
		var key, sortKey []string
		for _, d := range groupBy {
			switch d {
			case ReportDimensionUser:
				row.User = &ReportUser{Id: r.UserID, Name: r.UserName, Email: r.UserEmail}
				key = append(key, r.UserID.String())
				sortKey = append(sortKey, strings.ToLower(r.UserName+"\x00"+r.UserEmail))
				continue
			}
			if r.ActivityID != nil {
				// Atividade interna: um grupo por atividade, no lugar de
				// projeto, épico e issue (só uma vez, se vier mais de um).
				if row.Activity == nil {
					row.Activity = &TimeEntryActivity{Id: *r.ActivityID, Name: deref(r.ActivityName)}
					key = append(key, "a:"+r.ActivityID.String())
					sortKey = append(sortKey, "\x02"+strings.ToLower(deref(r.ActivityName)))
				}
				continue
			}
			switch d {
			case ReportDimensionProject:
				row.Project = &ReportProject{Key: deref(r.ProjectKey), Name: deref(r.ProjectName)}
				key = append(key, "p:"+deref(r.ProjectKey))
				sortKey = append(sortKey, "\x01"+deref(r.ProjectKey))
			case ReportDimensionEpic:
				if r.EpicKey == "" {
					key = append(key, "e:")
					sortKey = append(sortKey, "\x01\xff")
				} else {
					row.Epic = &ReportEpic{Key: r.EpicKey, Summary: deref(r.EpicSummary)}
					key = append(key, "e:"+r.EpicKey)
					sortKey = append(sortKey, "\x01"+issueSortKey(r.EpicKey))
				}
			case ReportDimensionIssue:
				row.Issue = &ReportIssue{Key: deref(r.IssueKey), Summary: deref(r.IssueSummary)}
				key = append(key, "i:"+deref(r.IssueKey))
				sortKey = append(sortKey, "\x01"+issueSortKey(deref(r.IssueKey)))
			}
		}
		k := strings.Join(key, "\x00")
		g, ok := groups[k]
		if !ok {
			g = &acc{row: row, sort: sortKey}
			groups[k] = g
			order = append(order, k)
		}
		g.row.Minutes += int(r.Minutes)
		g.row.EntryCount += int(r.EntryCount)
	}
	slices.SortFunc(order, func(a, b string) int {
		return slices.Compare(groups[a].sort, groups[b].sort)
	})
	out := make([]HoursReportRow, 0, len(order))
	for _, k := range order {
		out = append(out, groups[k].row)
	}
	return out
}

// issueSortKey ordena PROJ-2 antes de PROJ-10.
func issueSortKey(key string) string {
	i := strings.LastIndexByte(key, '-')
	if i < 0 {
		return key
	}
	n, err := strconv.Atoi(key[i+1:])
	if err != nil {
		return key
	}
	return fmt.Sprintf("%s-%012d", key[:i], n)
}

// reportCSV monta a planilha: UTF-8 com BOM, `;` e vírgula decimal, que é o
// que o Excel em português abre sem perguntar nada.
func reportCSV(r HoursReport) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("\uFEFF")
	w := csv.NewWriter(&buf)
	w.Comma = ';'
	w.UseCRLF = true

	hasActivity := false
	for _, row := range r.Rows {
		if row.Activity != nil {
			hasActivity = true
			break
		}
	}
	targetCols := false
	var header []string
	for _, d := range r.GroupBy {
		switch d {
		case ReportDimensionUser:
			header = append(header, "Pessoa", "E-mail")
		case ReportDimensionProject:
			header = append(header, "Projeto (chave)", "Projeto")
			targetCols = true
		case ReportDimensionEpic:
			header = append(header, "Épico (chave)", "Épico")
			targetCols = true
		case ReportDimensionIssue:
			header = append(header, "Issue", "Título")
			targetCols = true
		}
	}
	withActivity := targetCols && hasActivity
	if withActivity {
		header = append(header, "Atividade interna")
	}
	header = append(header, "Horas", "Minutos", "Lançamentos")
	if err := w.Write(header); err != nil {
		return nil, err
	}
	for _, row := range r.Rows {
		var rec []string
		for _, d := range r.GroupBy {
			switch d {
			case ReportDimensionUser:
				rec = append(rec, csvSafe(row.User.Name), csvSafe(row.User.Email))
			case ReportDimensionProject:
				if row.Project != nil {
					rec = append(rec, csvSafe(row.Project.Key), csvSafe(row.Project.Name))
				} else {
					rec = append(rec, "", "")
				}
			case ReportDimensionEpic:
				if row.Epic != nil {
					rec = append(rec, csvSafe(row.Epic.Key), csvSafe(row.Epic.Summary))
				} else if row.Activity == nil {
					rec = append(rec, "", "Sem épico")
				} else {
					rec = append(rec, "", "")
				}
			case ReportDimensionIssue:
				if row.Issue != nil {
					rec = append(rec, csvSafe(row.Issue.Key), csvSafe(row.Issue.Summary))
				} else {
					rec = append(rec, "", "")
				}
			}
		}
		if withActivity {
			name := ""
			if row.Activity != nil {
				name = csvSafe(row.Activity.Name)
			}
			rec = append(rec, name)
		}
		rec = append(rec, hoursBR(row.Minutes), strconv.Itoa(row.Minutes), strconv.Itoa(row.EntryCount))
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	total := make([]string, len(header)-3)
	if len(total) > 0 {
		total[0] = "Total"
	}
	total = append(total, hoursBR(r.TotalMinutes), strconv.Itoa(r.TotalMinutes), strconv.Itoa(r.EntryCount))
	if err := w.Write(total); err != nil {
		return nil, err
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// hoursBR escreve minutos como horas com duas casas e vírgula: 90 -> "1,50".
func hoursBR(minutes int) string {
	return strings.Replace(strconv.FormatFloat(float64(minutes)/60, 'f', 2, 64), ".", ",", 1)
}

// csvSafe impede que um título de issue vire fórmula no Excel ("=HYPERLINK(...)").
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
