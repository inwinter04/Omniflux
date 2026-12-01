package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
)

type evaluationCaseInput struct {
	Input     map[string]any `json:"input"`
	MatchType string         `json:"match_type"`
	Expected  string         `json:"expected"`
}

type evaluationSetRequest struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Cases       []evaluationCaseInput `json:"cases"`
}

type evaluationSetResponse struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Cases       []evaluationCaseOutput `json:"cases"`
	CreatedAt   time.Time              `json:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
}

type evaluationCaseOutput struct {
	ID        string         `json:"id"`
	Input     map[string]any `json:"input"`
	MatchType string         `json:"match_type"`
	Expected  string         `json:"expected"`
}

type evaluatePromptRequest struct {
	VersionID           string   `json:"version_id"`
	EvaluationSetID     string   `json:"evaluation_set_id"`
	ModelServiceIDs     []string `json:"model_service_ids"`
	JudgeModelServiceID string   `json:"judge_model_service_id"`
}

type evaluationRunTarget struct {
	SetID          uuid.UUID
	CaseID         uuid.UUID
	MatchType      string
	Expected       string
	Input          map[string]any
	JudgeServiceID uuid.UUID
}

func (d ServerDeps) PromptEvaluationSets(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermEvaluationRead) != nil {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "EVALUATION_SET_LIST_FAILED", "failed-to-query-evaluation-sets")
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, name, description, created_at, updated_at FROM prompt_evaluation_sets
		WHERE organization_id = $1 AND asset_id = $2 ORDER BY created_at DESC
	`, principal.OrganizationID, assetID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "EVALUATION_SET_LIST_FAILED", "failed-to-query-evaluation-sets", nil)
		return
	}
	defer rows.Close()
	results := []evaluationSetResponse{}
	sets := map[uuid.UUID]int{}
	ids := []uuid.UUID{}
	for rows.Next() {
		var item evaluationSetResponse
		var id uuid.UUID
		if err := rows.Scan(&id, &item.Name, &item.Description, &item.CreatedAt, &item.UpdatedAt); err != nil {
			adminError(w, http.StatusInternalServerError, "EVALUATION_SET_LIST_FAILED", "failed-to-read-evaluation-sets", nil)
			return
		}
		item.ID, item.Cases = id.String(), []evaluationCaseOutput{}
		results = append(results, item)
		sets[id] = len(results) - 1
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		adminOK(w, results)
		return
	}
	caseRows, err := d.Pool.Query(r.Context(), `
		SELECT c.id, c.evaluation_set_id, c.input, c.match_type, c.expected
		FROM prompt_evaluation_cases c
		JOIN prompt_evaluation_sets s ON s.id = c.evaluation_set_id
		WHERE s.organization_id = $1 AND s.asset_id = $2 AND s.id = ANY($3)
		ORDER BY c.position, c.created_at
	`, principal.OrganizationID, assetID, ids)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "EVALUATION_SET_LIST_FAILED", "failed-to-query-test-cases", nil)
		return
	}
	defer caseRows.Close()
	for caseRows.Next() {
		var item evaluationCaseOutput
		var id, setID uuid.UUID
		if err := caseRows.Scan(&id, &setID, &item.Input, &item.MatchType, &item.Expected); err != nil {
			adminError(w, http.StatusInternalServerError, "EVALUATION_SET_LIST_FAILED", "failed-to-read-test-cases", nil)
			return
		}
		item.ID = id.String()
		if index, exists := sets[setID]; exists {
			results[index].Cases = append(results[index].Cases, item)
		}
	}
	adminOK(w, results)
}

func (d ServerDeps) CreatePromptEvaluationSet(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermEvaluationManage) != nil {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "EVALUATION_SET_CREATE_FAILED", "create-evaluation-set-failed")
		return
	}
	var body evaluationSetRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	if err := validateEvaluationSet(body); err != nil {
		writeAssetError(w, err, "EVALUATION_SET_CREATE_FAILED", "create-evaluation-set-failed")
		return
	}
	setID := uuid.New()
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO prompt_evaluation_sets(id, organization_id, asset_id, name, description, created_by)
			SELECT $1,$2,$3,$4,$5,$6 WHERE EXISTS(SELECT 1 FROM assets WHERE id=$3 AND organization_id=$2)
		`, setID, principal.OrganizationID, assetID, strings.TrimSpace(body.Name), strings.TrimSpace(body.Description), principal.UserID); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM prompt_evaluation_sets WHERE id=$1)`, setID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return assetError(http.StatusNotFound, "ASSET_NOT_FOUND", "asset-does-not-exist-or-does")
		}
		for index, item := range body.Cases {
			input, _ := json.Marshal(item.Input)
			if _, err := tx.Exec(r.Context(), `
				INSERT INTO prompt_evaluation_cases(evaluation_set_id, input, match_type, expected, position)
				VALUES ($1,$2,$3,$4,$5)
			`, setID, input, item.MatchType, item.Expected, index); err != nil {
				return err
			}
		}
		_, err := tx.Exec(r.Context(), `
			INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, after_state)
			VALUES ($1,$2,'user','evaluation_set.created','evaluation_set',$3,$4)
		`, principal.OrganizationID, principal.UserID, setID.String(), auditJSON(map[string]any{"asset_id": assetID.String(), "name": body.Name, "cases": len(body.Cases)}))
		return err
	})
	if err != nil {
		writeAssetError(w, err, "EVALUATION_SET_CREATE_FAILED", "create-evaluation-set-failed")
		return
	}
	adminOK(w, map[string]string{"id": setID.String()})
}

func (d ServerDeps) DeletePromptEvaluationSet(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermEvaluationManage) != nil {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "EVALUATION_SET_DELETE_FAILED", "failed-to-delete-the-evaluation-set")
		return
	}
	setID, parseErr := uuid.Parse(chi.URLParam(r, "setID"))
	if parseErr != nil {
		adminError(w, http.StatusBadRequest, "EVALUATION_SET_ID_INVALID", "invalid-evaluation-set-id", nil)
		return
	}
	// 测试集删除后记录已不存在,审计里记下名称与用例数,和创建 / 更新保持同样的可追溯性。
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		var name string
		var caseCount int
		if err := tx.QueryRow(r.Context(), `
			SELECT s.name, (SELECT count(*) FROM prompt_evaluation_cases c WHERE c.evaluation_set_id = s.id)
			FROM prompt_evaluation_sets s
			WHERE s.id = $1 AND s.organization_id = $2 AND s.asset_id = $3
			FOR UPDATE
		`, setID, principal.OrganizationID, assetID).Scan(&name, &caseCount); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM prompt_evaluation_sets WHERE id = $1`, setID); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID,
			"evaluation_set.deleted", "evaluation_set", setID.String(),
			map[string]any{"asset_id": assetID.String(), "name": name, "cases": caseCount}, nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "EVALUATION_SET_NOT_FOUND", "evaluation-set-does-not-exist", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "EVALUATION_SET_DELETE_FAILED", "failed-to-delete-the-evaluation-set", nil)
		return
	}
	adminOK(w, nil)
}

func (d ServerDeps) EvaluatePromptAsset(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermEvaluationManage) != nil {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "PROMPT_EVALUATION_FAILED", "evaluation-run-failed")
		return
	}
	var body evaluatePromptRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	setID, parseErr := uuid.Parse(body.EvaluationSetID)
	if parseErr != nil {
		adminError(w, http.StatusBadRequest, "EVALUATION_SET_ID_INVALID", "invalid-evaluation-set-id", nil)
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT c.id, c.input, c.match_type, c.expected FROM prompt_evaluation_cases c
		JOIN prompt_evaluation_sets s ON s.id = c.evaluation_set_id
		WHERE s.id=$1 AND s.organization_id=$2 AND s.asset_id=$3
		ORDER BY c.position, c.created_at LIMIT 51
	`, setID, principal.OrganizationID, assetID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "PROMPT_EVALUATION_FAILED", "failed-to-query-test-cases", nil)
		return
	}
	type caseItem struct {
		id        uuid.UUID
		input     map[string]any
		matchType string
		expected  string
	}
	cases := []caseItem{}
	for rows.Next() {
		var item caseItem
		if err := rows.Scan(&item.id, &item.input, &item.matchType, &item.expected); err != nil {
			rows.Close()
			adminError(w, http.StatusInternalServerError, "PROMPT_EVALUATION_FAILED", "failed-to-read-test-cases", nil)
			return
		}
		cases = append(cases, item)
	}
	rows.Close()
	if len(cases) == 0 || len(cases) > 50 {
		adminError(w, http.StatusBadRequest, "EVALUATION_CASE_COUNT_INVALID", "an-evaluation-set-must-contain-1", nil)
		return
	}
	hasJudge := false
	for _, item := range cases {
		if item.matchType == "judge" {
			hasJudge = true
			break
		}
	}
	var judgeServiceID uuid.UUID
	if hasJudge {
		if body.JudgeModelServiceID == "" {
			adminError(w, http.StatusBadRequest, "EVALUATION_JUDGE_MODEL_REQUIRED", "judge-model-service-is-required-for-ai-review-cases", nil)
			return
		}
		parsedID, parseErr := uuid.Parse(body.JudgeModelServiceID)
		if parseErr != nil {
			adminError(w, http.StatusBadRequest, "SERVICE_ID_INVALID", "invalid-model-service-id", nil)
			return
		}
		judgeServiceID = parsedID
		var count int
		if err := d.Pool.QueryRow(r.Context(), `SELECT count(*) FROM model_services WHERE id = $1 AND organization_id = $2 AND status = 'active'`, judgeServiceID, principal.OrganizationID).Scan(&count); err != nil {
			adminError(w, http.StatusInternalServerError, "PROMPT_EVALUATION_FAILED", "evaluation-run-failed", nil)
			return
		}
		if count != 1 {
			adminError(w, http.StatusBadRequest, "SERVICE_NOT_FOUND", "model-service-does-not-exist-is", nil)
			return
		}
	}
	type job struct {
		caseIndex  int
		serviceID  uuid.UUID
		runContext promptRunContext
	}
	jobs := []job{}
	for index, item := range cases {
		runContext, err := d.preparePromptRun(r.Context(), principal, assetID, body.VersionID, item.input, body.ModelServiceIDs)
		if err != nil {
			writeAssetError(w, err, "PROMPT_EVALUATION_FAILED", "evaluation-run-failed")
			return
		}
		for _, serviceID := range runContext.serviceIDs {
			jobs = append(jobs, job{caseIndex: index, serviceID: serviceID, runContext: runContext})
		}
	}
	groupID := uuid.New()
	results := make([]promptRunResponse, len(jobs))
	work := make(chan int)
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range work {
				current := jobs[index]
				item := cases[current.caseIndex]
				target := &evaluationRunTarget{
					SetID: setID, CaseID: item.id, MatchType: item.matchType, Expected: item.expected,
					Input: item.input, JudgeServiceID: judgeServiceID,
				}
				results[index] = d.executePromptRun(r.Context(), principal, groupID, "evaluation", assetID, current.runContext, current.serviceID, target)
			}
		}()
	}
	for index := range jobs {
		work <- index
	}
	close(work)
	wg.Wait()
	summary := summarizeEvaluationRuns(results)
	if hasJudge {
		var judgeCost float64
		if err := d.Pool.QueryRow(r.Context(), `
			SELECT COALESCE(sum(cost), 0) FROM prompt_runs
			WHERE organization_id = $1 AND group_id = $2
			  AND id IN (SELECT judge_run_id FROM prompt_runs WHERE organization_id = $1 AND group_id = $2 AND judge_run_id IS NOT NULL)
		`, principal.OrganizationID, groupID).Scan(&judgeCost); err != nil {
			adminError(w, http.StatusInternalServerError, "PROMPT_EVALUATION_FAILED", "evaluation-run-failed", nil)
			return
		}
		summary["total_cost"] = summary["total_cost"].(float64) + judgeCost
	}
	serviceScores, err := d.evaluationServiceScores(r.Context(), principal.OrganizationID, results)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "PROMPT_EVALUATION_FAILED", "failed-to-query-model-services", nil)
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `
		INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, after_state)
		VALUES ($1,$2,'user','prompt_evaluation.executed','asset',$3,$4)
	`, principal.OrganizationID, principal.UserID, assetID.String(), auditJSON(map[string]any{"group_id": groupID.String(), "evaluation_set_id": setID.String(), "runs": len(results), "summary": summary}))
	adminOK(w, map[string]any{"group_id": groupID.String(), "runs": results, "summary": summary, "model_service_scores": serviceScores})
}

// evaluationServiceScores 只统计被测运行的 AI 评审得分,评审调用本身不参与均分。
func (d ServerDeps) evaluationServiceScores(ctx context.Context, organizationID uuid.UUID, results []promptRunResponse) ([]map[string]any, error) {
	totals := map[uuid.UUID]float64{}
	counts := map[uuid.UUID]int{}
	serviceIDs := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	for _, item := range results {
		serviceID, err := uuid.Parse(item.ModelServiceID)
		if err != nil || seen[serviceID] {
			continue
		}
		seen[serviceID] = true
		serviceIDs = append(serviceIDs, serviceID)
	}
	if len(serviceIDs) == 0 {
		return []map[string]any{}, nil
	}
	names := map[uuid.UUID]string{}
	rows, err := d.Pool.Query(ctx, `SELECT id, name FROM model_services WHERE organization_id = $1 AND id = ANY($2)`, organizationID, serviceIDs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, err
		}
		names[id] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, item := range results {
		if item.EvaluationMatchType != "judge" || item.Score == nil {
			continue
		}
		serviceID, err := uuid.Parse(item.ModelServiceID)
		if err != nil {
			continue
		}
		totals[serviceID] += *item.Score
		counts[serviceID]++
	}
	scores := []map[string]any{}
	for _, serviceID := range serviceIDs {
		var average any
		if counts[serviceID] > 0 {
			average = totals[serviceID] / float64(counts[serviceID])
		}
		scores = append(scores, map[string]any{
			"model_service_id":   serviceID.String(),
			"model_service_name": names[serviceID],
			"average_score":      average,
		})
	}
	return scores, nil
}

func validateEvaluationSet(body evaluationSetRequest) error {
	if strings.TrimSpace(body.Name) == "" {
		return assetError(http.StatusBadRequest, "EVALUATION_SET_NAME_REQUIRED", "enter-an-evaluation-set-name")
	}
	if len(body.Cases) == 0 || len(body.Cases) > 50 {
		return assetError(http.StatusBadRequest, "EVALUATION_CASE_COUNT_INVALID", "an-evaluation-set-must-contain-1")
	}
	for _, item := range body.Cases {
		if len(item.Expected) == 0 || len(item.Expected) > 10000 {
			return assetError(http.StatusBadRequest, "EVALUATION_EXPECTED_INVALID", "each-case-needs-expected-content-of")
		}
		switch item.MatchType {
		case "exact", "contains", "judge":
		case "regex":
			if len(item.Expected) > 500 {
				return assetError(http.StatusBadRequest, "EVALUATION_REGEX_TOO_LONG", "regex-cannot-exceed-500-characters")
			}
			if _, err := regexp.Compile(item.Expected); err != nil {
				return assetError(http.StatusBadRequest, "EVALUATION_REGEX_INVALID", "evaluationRegexInvalid", map[string]any{"detail": err.Error()})
			}
		default:
			return assetError(http.StatusBadRequest, "EVALUATION_MATCH_TYPE_INVALID", "match-rules-support-only-exact-contains")
		}
	}
	return nil
}

func evaluatePromptOutput(matchType, expected, output string) (bool, float64) {
	output = strings.TrimSpace(output)
	expected = strings.TrimSpace(expected)
	matched := false
	switch matchType {
	case "exact":
		matched = output == expected
	case "contains":
		matched = strings.Contains(output, expected)
	case "regex":
		pattern, err := regexp.Compile(expected)
		matched = err == nil && pattern.MatchString(output)
	}
	if matched {
		return true, 1
	}
	return false, 0
}

type applyEvaluationQualityScoreRequest struct {
	ModelServiceID string `json:"model_service_id"`
}

// ApplyEvaluationQualityScore 把一次评估中某个模型服务的 AI 评审均分写回实际命中的候选模型。
func (d ServerDeps) ApplyEvaluationQualityScore(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermEvaluationRead) != nil {
		return
	}
	if d.requirePermission(w, principal, auth.PermModelServiceManage) != nil {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "EVALUATION_QUALITY_SCORE_APPLY_FAILED", "failed-to-apply-evaluation-quality-score")
		return
	}
	groupID, parseErr := uuid.Parse(chi.URLParam(r, "groupID"))
	if parseErr != nil {
		adminError(w, http.StatusBadRequest, "EVALUATION_GROUP_ID_INVALID", "invalid-evaluation-group-id", nil)
		return
	}
	var body applyEvaluationQualityScoreRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	serviceID, parseErr := uuid.Parse(body.ModelServiceID)
	if parseErr != nil {
		adminError(w, http.StatusBadRequest, "SERVICE_ID_INVALID", "invalid-model-service-id", nil)
		return
	}
	var scoredRuns int
	if err := d.Pool.QueryRow(r.Context(), `
		SELECT count(*) FROM prompt_runs
		WHERE organization_id = $1 AND asset_id = $2 AND group_id = $3
		  AND model_service_id = $4 AND judge_run_id IS NOT NULL AND score IS NOT NULL
	`, principal.OrganizationID, assetID, groupID, serviceID).Scan(&scoredRuns); err != nil {
		d.Logger.Warn("apply evaluation quality score failed", "error", err)
		adminError(w, http.StatusInternalServerError, "EVALUATION_QUALITY_SCORE_APPLY_FAILED", "failed-to-apply-evaluation-quality-score", nil)
		return
	}
	if scoredRuns == 0 {
		adminError(w, http.StatusBadRequest, "EVALUATION_JUDGE_RUNS_NOT_FOUND", "no-ai-review-runs-found-for-this-model-service", nil)
		return
	}
	var evaluationSetID uuid.UUID
	if err := d.Pool.QueryRow(r.Context(), `
		SELECT evaluation_set_id FROM prompt_runs
		WHERE organization_id = $1 AND asset_id = $2 AND group_id = $3
		  AND model_service_id = $4 AND judge_run_id IS NOT NULL AND score IS NOT NULL
		LIMIT 1
	`, principal.OrganizationID, assetID, groupID, serviceID).Scan(&evaluationSetID); err != nil {
		d.Logger.Warn("apply evaluation quality score failed", "error", err)
		adminError(w, http.StatusInternalServerError, "EVALUATION_QUALITY_SCORE_APPLY_FAILED", "failed-to-apply-evaluation-quality-score", nil)
		return
	}
	updatedCandidates := 0
	unresolvedRuns := 0
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			SELECT count(*) FROM (
				SELECT r.id FROM prompt_runs r
				WHERE r.organization_id = $1 AND r.asset_id = $2 AND r.group_id = $3
				  AND r.model_service_id = $4 AND r.judge_run_id IS NOT NULL AND r.score IS NOT NULL
				  AND NOT EXISTS (
					SELECT 1 FROM model_candidates mc
					JOIN provider_accounts pa ON pa.id = mc.provider_account_id
					WHERE mc.model_service_id = r.model_service_id
					  AND mc.upstream_model = r.upstream_model
					  AND pa.provider = r.provider
				  )
			) unmatched_runs
		`, principal.OrganizationID, assetID, groupID, serviceID).Scan(&unresolvedRuns); err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `
			SELECT mc.id, mc.quality_score::float8, (AVG(r.score) / 5)::float8
			FROM prompt_runs r
			JOIN model_candidates mc
			  ON mc.model_service_id = r.model_service_id
			JOIN provider_accounts pa
			  ON pa.id = mc.provider_account_id
			WHERE r.organization_id = $1 AND r.asset_id = $2 AND r.group_id = $3
			  AND r.model_service_id = $4 AND r.judge_run_id IS NOT NULL AND r.score IS NOT NULL
			  AND mc.upstream_model = r.upstream_model AND pa.provider = r.provider
			GROUP BY mc.id, mc.quality_score
			ORDER BY mc.id
		`, principal.OrganizationID, assetID, groupID, serviceID)
		if err != nil {
			return err
		}
		type candidateScore struct {
			id     uuid.UUID
			before float64
			after  float64
		}
		candidates := []candidateScore{}
		for rows.Next() {
			var item candidateScore
			if err := rows.Scan(&item.id, &item.before, &item.after); err != nil {
				rows.Close()
				return err
			}
			candidates = append(candidates, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, item := range candidates {
			tag, err := tx.Exec(r.Context(), `
				UPDATE model_candidates SET quality_score = $2, updated_at = now() WHERE id = $1
			`, item.id, item.after)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
			auditState := map[string]any{
				"group_id":          groupID.String(),
				"evaluation_set_id": evaluationSetID,
				"quality_score":     item.after,
			}
			beforeState := map[string]any{
				"group_id":          groupID.String(),
				"evaluation_set_id": evaluationSetID,
				"quality_score":     item.before,
			}
			if err := writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID,
				"model_candidate.quality_score_updated", "model_candidate", item.id.String(),
				beforeState, auditState); err != nil {
				return err
			}
			updatedCandidates++
		}
		return nil
	})
	if err != nil {
		d.Logger.Warn("apply evaluation quality score failed", "error", err)
		adminError(w, http.StatusInternalServerError, "EVALUATION_QUALITY_SCORE_APPLY_FAILED", "failed-to-apply-evaluation-quality-score", nil)
		return
	}
	adminOK(w, map[string]any{"updated_candidates": updatedCandidates, "unresolved_runs": unresolvedRuns})
}

// parseJudgeEvaluation 严格解析评审模型输出:只接受一个完整 JSON 对象,分数必须是不带小数的 1-5。
func parseJudgeEvaluation(raw string) (float64, string, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var payload struct {
		Score  json.Number `json:"score"`
		Reason *string     `json:"reason"`
	}
	if err := decoder.Decode(&payload); err != nil {
		return 0, "", err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return 0, "", errors.New("expected one JSON object")
		}
		return 0, "", err
	}
	value, err := payload.Score.Int64()
	if err != nil || value < 1 || value > 5 {
		return 0, "", errors.New("score must be an integer from 1 to 5")
	}
	if payload.Reason == nil {
		return 0, "", errors.New("reason is required")
	}
	return float64(value), *payload.Reason, nil
}

func summarizeEvaluationRuns(results []promptRunResponse) map[string]any {
	total := len(results)
	successful, matched := 0, 0
	cost := 0.0
	latency := 0
	var judgeScoreTotal float64
	judgeCount, judgeFailedCount := 0, 0
	for _, item := range results {
		if item.Status == "success" {
			successful++
		}
		if item.Matched != nil && *item.Matched {
			matched++
		}
		cost += item.Cost
		latency += item.TotalMS
		if item.EvaluationMatchType == "judge" {
			judgeCount++
			if item.Score == nil {
				judgeFailedCount++
			} else {
				judgeScoreTotal += *item.Score
			}
		}
	}
	summary := map[string]any{"total": total, "successful": successful, "matched": matched, "total_cost": cost}
	if total > 0 {
		summary["accuracy"] = float64(matched) / float64(total)
		summary["average_latency_ms"] = latency / total
	}
	var averageScore any
	if judgeCount-judgeFailedCount > 0 {
		averageScore = judgeScoreTotal / float64(judgeCount-judgeFailedCount)
	}
	summary["average_score"] = averageScore
	summary["judge_count"] = judgeCount
	summary["judge_failed_count"] = judgeFailedCount
	return summary
}
