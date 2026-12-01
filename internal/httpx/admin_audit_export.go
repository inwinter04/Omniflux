package httpx

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/auth"
)

// AuditEventsExport 导出当前组织与筛选条件命中的审计事件 CSV。
func (d ServerDeps) AuditEventsExport(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermAuditRead) != nil {
		return
	}
	whereSQL, args, err := buildAuditFilters(r, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusBadRequest, "AUDIT_FILTER_INVALID", "invalid-audit-filter", nil)
		return
	}
	// 先用同一筛选条件取导出上限内的行数,并把导出动作写入审计;审计失败时不下发任何 CSV。
	var exportedRows int64
	if err := d.Pool.QueryRow(r.Context(), `
		SELECT LEAST(count(*), 50000)
		FROM audit_events e
		WHERE `+whereSQL, args...).Scan(&exportedRows); err != nil {
		adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
		return
	}
	if err := writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID,
		"audit.exported", "audit_event", "export", nil,
		map[string]any{"filters": auditFilterSummary(r), "rows": int(exportedRows)}); err != nil {
		adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
		return
	}

	rows, err := d.Pool.Query(r.Context(), `
		SELECT e.id, e.created_at, e.actor_type, COALESCE(u.email, ''),
		       e.action, e.resource_type, COALESCE(e.resource_id, ''), e.result,
		       COALESCE(host(e.ip_address), ''), COALESCE(e.user_agent, ''),
		       COALESCE(e.request_id::text, ''), e.before_state::text, e.after_state::text
		FROM audit_events e
		LEFT JOIN users u ON u.id = e.actor_user_id
		WHERE `+whereSQL+`
		ORDER BY e.created_at DESC
		LIMIT 50000
	`, args...)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-events.csv"`)
	writer := csv.NewWriter(w)
	if err := writer.Write([]string{
		"id", "created_at", "actor_type", "actor_name", "action", "resource_type", "resource_id",
		"result", "ip_address", "user_agent", "request_id", "before_state", "after_state",
	}); err != nil {
		return
	}

	// 与用量导出一致,查询结果边读边写,不在内存里缓存全部审计快照。
	var stateBuffer bytes.Buffer
	for rows.Next() {
		var id uuid.UUID
		var createdAt time.Time
		var beforeRaw, afterRaw []byte
		record := make([]string, 13)
		if err := rows.Scan(&id, &createdAt, &record[2], &record[3], &record[4], &record[5], &record[6],
			&record[7], &record[8], &record[9], &record[10], &beforeRaw, &afterRaw); err != nil {
			adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
			return
		}
		record[0] = id.String()
		record[1] = createdAt.Format(time.RFC3339)
		stateBuffer.Reset()
		if err := json.Compact(&stateBuffer, beforeRaw); err != nil {
			adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
			return
		}
		record[11] = stateBuffer.String()
		stateBuffer.Reset()
		if err := json.Compact(&stateBuffer, afterRaw); err != nil {
			adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
			return
		}
		record[12] = stateBuffer.String()
		if err := writer.Write(record); err != nil {
			return
		}
	}
	if err := rows.Err(); err != nil {
		adminError(w, http.StatusInternalServerError, "AUDIT_EXPORT_FAILED", "failed-to-export-audit-events", nil)
		return
	}
	writer.Flush()
}

// auditFilterSummary 提取实际参与导出筛选的业务参数,供审计事件记录筛选摘要。
func auditFilterSummary(r *http.Request) map[string]string {
	summary := map[string]string{}
	for _, key := range []string{
		"actor_type", "action", "resource_type", "resource_id", "result", "start_time", "end_time",
	} {
		if value := r.URL.Query().Get(key); value != "" {
			summary[key] = value
		}
	}
	return summary
}
