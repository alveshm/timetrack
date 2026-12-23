import createClient, { type ClientOptions, type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema.gen";

export type { components, paths };

export type Health = components["schemas"]["Health"];
export type HealthStatus = components["schemas"]["HealthStatus"];
export type Version = components["schemas"]["Version"];
export type ApiError = components["schemas"]["Error"];
export type Me = components["schemas"]["Me"];
export type Role = components["schemas"]["Role"];
export type Activity = components["schemas"]["Activity"];
export type User = components["schemas"]["User"];
export type Team = components["schemas"]["Team"];
export type TeamMember = components["schemas"]["TeamMember"];
export type JiraConnection = components["schemas"]["JiraConnection"];
export type JiraConnectionStatus = components["schemas"]["JiraConnectionStatus"];
export type Timesheet = components["schemas"]["Timesheet"];
export type TimesheetStatus = components["schemas"]["TimesheetStatus"];
export type TeamTimesheetSummary = components["schemas"]["TeamTimesheetSummary"];
export type ClosedPeriod = components["schemas"]["ClosedPeriod"];
export type JiraIssue = components["schemas"]["JiraIssue"];
export type JiraIssuePicker = components["schemas"]["JiraIssuePicker"];
export type JiraProject = components["schemas"]["JiraProject"];
export type JiraIssueType = components["schemas"]["JiraIssueType"];
export type JiraIssueCreate = components["schemas"]["JiraIssueCreate"];
export type JiraIssueCreated = components["schemas"]["JiraIssueCreated"];
export type JiraCreateError = components["schemas"]["JiraCreateError"];
export type TimeEntry = components["schemas"]["TimeEntry"];
export type TimerState = components["schemas"]["TimerState"];
export type TimerStatus = components["schemas"]["TimerStatus"];
export type JiraWorklogSync = components["schemas"]["JiraWorklogSync"];
export type JiraWorklogSummary = components["schemas"]["JiraWorklogSummary"];
export type JiraWorklogFailure = components["schemas"]["JiraWorklogFailure"];
export type HoursReport = components["schemas"]["HoursReport"];
export type HoursReportRow = components["schemas"]["HoursReportRow"];
export type ReportDimension = components["schemas"]["ReportDimension"];
export type ReportScope = components["schemas"]["ReportScope"];
export type Spreadsheet = components["schemas"]["Spreadsheet"];
export type SpreadsheetMonth = components["schemas"]["SpreadsheetMonth"];
export type SpreadsheetSource = components["schemas"]["SpreadsheetSource"];
export type SpreadsheetLink = components["schemas"]["SpreadsheetLink"];
export type OutlookConnection = components["schemas"]["OutlookConnection"];
export type CalendarSuggestion = components["schemas"]["CalendarSuggestion"];

/** Cabeçalho com o token anti-CSRF da sessão (vem em `GET /me`). */
export const CSRF_HEADER = "X-CSRF-Token";

const SAFE_METHODS = new Set(["GET", "HEAD", "OPTIONS"]);

/**
 * Middleware que manda o token anti-CSRF em toda requisição que altera dados.
 * Sem ele a API responde 403 a POST, PUT, PATCH e DELETE.
 */
export function csrfMiddleware(getToken: () => string | undefined): Middleware {
  return {
    onRequest({ request }) {
      const token = getToken();
      if (token && !SAFE_METHODS.has(request.method.toUpperCase())) {
        request.headers.set(CSRF_HEADER, token);
      }
      return request;
    },
  };
}

/**
 * Cria um cliente tipado da API. Por padrão aponta para `/api/v1`, que o Vite
 * encaminha para a API Go em desenvolvimento. O cookie de sessão vai junto
 * (`credentials: "include"`).
 */
export function createApiClient(options: ClientOptions = {}) {
  return createClient<paths>({ baseUrl: "/api/v1", credentials: "include", ...options });
}

export type ApiClient = ReturnType<typeof createApiClient>;
