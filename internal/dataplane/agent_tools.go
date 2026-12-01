package dataplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/maximhq/bifrost/core/schemas"

	"github.com/inwinter04/omniflux/internal/asset"
	"github.com/inwinter04/omniflux/internal/mcpx"
)

const maxAgentToolRounds = 8

type AgentToolEvent struct {
	Type     string
	Delta    string
	ToolCall mcpx.ToolResult
}

// RunAgentConversation 为调试和数据面共享 MCP 工具循环；onEvent 为空时只返回最终结果。
func (d Deps) RunAgentConversation(ctx context.Context, run AgentRunContext, stream bool,
	onEvent func(AgentToolEvent)) (DebugResult, error) {
	bindings := make([]mcpx.Binding, 0, len(run.Spec.MCPTools))
	for _, item := range run.Spec.MCPTools {
		bindings = append(bindings, mcpx.Binding{ServerID: item.ServerID, Tools: item.Tools})
	}
	tools, err := mcpx.NewService(d.Pool, d.MasterKey).PrepareRun(ctx, run.OrganizationID, bindings)
	if err != nil {
		return DebugResult{}, err
	}
	defer func() { _ = tools.Cleanup() }()
	params := AgentChatParameters(run.Spec, run.PromptSpec)
	if params == nil {
		params = &schemas.ChatParameters{}
	}
	params.Tools = tools.Tools()
	if len(params.Tools) == 0 {
		return d.runAgentWithoutTools(ctx, run, stream, onEvent)
	}

	messages := make([]schemas.ChatMessage, len(run.Input))
	copy(messages, run.Input)
	result := DebugResult{}
	for round := 0; round < maxAgentToolRounds; round++ {
		roundResult, err := d.callAgentModelQuiet(ctx, run.OrganizationID, run.Spec.ModelServiceID, messages, params)
		if err != nil {
			return result, err
		}
		mergeAgentResults(&result, roundResult)
		if len(roundResult.ToolCalls) == 0 {
			if onEvent != nil && roundResult.Response != "" {
				onEvent(AgentToolEvent{Type: "delta", Delta: roundResult.Response})
			}
			result.Response = roundResult.Response
			return result, nil
		}
		assistant := AgentTextMessage(schemas.ChatMessageRoleAssistant, roundResult.Response)
		assistant.ChatAssistantMessage = &schemas.ChatAssistantMessage{ToolCalls: roundResult.ToolCalls}
		messages = append(messages, assistant)
		for _, call := range roundResult.ToolCalls {
			externalName := ""
			if call.Function.Name != nil {
				externalName = *call.Function.Name
			}
			arguments := call.Function.Arguments
			if arguments == "" {
				arguments = "{}"
			}
			callResult := tools.Execute(ctx, externalName, arguments)
			if callResult.ServerID == "" {
				callResult.ServerName = "unknown"
				callResult.Error = "tool is not allowed"
			}
			if onEvent != nil {
				onEvent(AgentToolEvent{Type: "tool_call", ToolCall: callResult})
			}
			if err := d.recordAgentToolCall(ctx, run, callResult); err != nil {
				return result, err
			}
			content := callResult.Result
			if !callResult.Success {
				content = callResult.Error
			}
			if content == "" {
				content = "empty tool result"
			}
			isError := !callResult.Success
			callID := "omniflux-tool-" + resultExternalName(callResult.ExternalToolName, externalName)
			if call.ID != nil && *call.ID != "" {
				callID = *call.ID
			}
			messages = append(messages, schemas.ChatMessage{
				Role: schemas.ChatMessageRoleTool, Content: agentTextContent(content),
				ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: &callID, IsError: &isError},
			})
			if onEvent != nil {
				onEvent(AgentToolEvent{Type: "tool_result", ToolCall: callResult})
			}
		}
	}
	return result, agentInputError("agent_tool_limit_reached", "Agent tool call limit reached.")
}

func (d Deps) runAgentWithoutTools(ctx context.Context, run AgentRunContext, stream bool,
	onEvent func(AgentToolEvent)) (DebugResult, error) {
	serviceID, _ := uuid.Parse(run.Spec.ModelServiceID)
	if !stream || onEvent == nil {
		return d.DebugConversation(ctx, run.OrganizationID, serviceID, run.Input, AgentChatParameters(run.Spec, run.PromptSpec))
	}
	events, err := d.DebugConversationStream(ctx, run.OrganizationID, serviceID, run.Input, AgentChatParameters(run.Spec, run.PromptSpec))
	if err != nil {
		return DebugResult{}, err
	}
	result := DebugResult{}
	for event := range events {
		if event.Err != nil {
			return result, event.Err
		}
		if event.Delta != "" {
			onEvent(AgentToolEvent{Type: "delta", Delta: event.Delta})
		}
		if event.Result != nil {
			result = *event.Result
		}
	}
	return result, nil
}

func (d Deps) callAgentModelQuiet(ctx context.Context, organizationID uuid.UUID, serviceID string,
	messages []schemas.ChatMessage, params *schemas.ChatParameters) (DebugResult, error) {
	parsedServiceID, _ := uuid.Parse(serviceID)
	events, err := d.DebugConversationStreamQuiet(ctx, organizationID, parsedServiceID, messages, params, true)
	if err != nil {
		return DebugResult{}, err
	}
	var result DebugResult
	for event := range events {
		if event.Err != nil {
			return result, event.Err
		}
		if event.Result != nil {
			result = *event.Result
		}
	}
	return result, nil
}

func mergeAgentResults(total *DebugResult, round DebugResult) {
	total.InputTokens += round.InputTokens
	total.OutputTokens += round.OutputTokens
	total.CachedTokens += round.CachedTokens
	total.ReasoningTokens += round.ReasoningTokens
	total.Cost += round.Cost
	if total.FirstTokenMS == nil {
		total.FirstTokenMS = round.FirstTokenMS
	}
	if round.Provider != "" {
		total.Provider = round.Provider
	}
	if round.UpstreamModel != "" {
		total.UpstreamModel = round.UpstreamModel
	}
	if round.Currency != "" {
		total.Currency = round.Currency
	}
	total.TotalMS += round.TotalMS
}

func agentTextContent(value string) *schemas.ChatMessageContent {
	content := value
	return &schemas.ChatMessageContent{ContentStr: &content}
}

func (d Deps) recordAgentToolCall(ctx context.Context, run AgentRunContext, result mcpx.ToolResult) error {
	return pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		serverID, _ := uuid.Parse(result.ServerID)
		var serverValue any
		if serverID != uuid.Nil {
			serverValue = serverID
		}
		arguments := strings.TrimSpace(result.Arguments)
		if arguments == "" {
			arguments = "{}"
		}
		rawArguments, err := json.Marshal(arguments)
		if err != nil {
			return err
		}
		if json.Valid([]byte(arguments)) {
			rawArguments = []byte(arguments)
		}
		errorMessage := any(nil)
		if result.Error != "" {
			errorMessage = result.Error
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_tool_calls(organization_id, run_id, session_id, server_id, server_name,
				tool, external_tool_name, arguments, success, result, error_message, duration_ms)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11,$12)
		`, run.OrganizationID, run.RunID, run.SessionID, serverValue, result.ServerName, result.Tool,
			result.ExternalToolName, string(rawArguments), result.Success, result.Result, errorMessage, result.DurationMS); err != nil {
			return err
		}
		auditAfter := map[string]any{
			"run_id": run.RunID.String(), "session_id": run.SessionID.String(), "server_id": result.ServerID,
			"server": result.ServerName, "tool": result.Tool, "success": result.Success,
			"duration_ms": result.DurationMS,
		}
		if !result.Success {
			auditAfter["reason"] = result.Error
		}
		resourceID := run.RunID.String()
		if result.ServerID != "" {
			resourceID += ":" + result.Tool
		}
		actorType, actorUser, projectID, applicationID, apiKeyID := agentActorColumns(run.Actor)
		auditResult := map[bool]string{true: "success", false: "failure"}[result.Success]
		_, err = tx.Exec(ctx, `
			INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, result, after_state)
			VALUES ($1,$2,$3,'agent.tool_called','agent_tool_call',$4,$5,$6)
		`, run.OrganizationID, actorUser, actorType, resourceID,
			auditResult, auditAfter)
		_ = projectID
		_ = applicationID
		_ = apiKeyID
		return err
	})
}

func agentActorColumns(actor AgentActor) (string, any, any, any, any) {
	if actor.Channel == "api" {
		var project, application, key any
		if actor.ProjectID != nil {
			project = *actor.ProjectID
		}
		if actor.ApplicationID != nil {
			application = *actor.ApplicationID
		}
		if actor.APIKeyID != nil {
			key = *actor.APIKeyID
		}
		return "api_key", nil, project, application, key
	}
	var user any
	if actor.UserID != nil {
		user = *actor.UserID
	}
	return "user", user, nil, nil, nil
}

func agentToolBindings(spec asset.AgentSpec) []mcpx.Binding {
	bindings := make([]mcpx.Binding, 0, len(spec.MCPTools))
	for _, item := range spec.MCPTools {
		bindings = append(bindings, mcpx.Binding{ServerID: item.ServerID, Tools: item.Tools})
	}
	return bindings
}

func resultExternalName(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
func (d Deps) handleAgentTools(w http.ResponseWriter, r *http.Request, keyCtx *apiKeyContext, requestID uuid.UUID,
	svc resolvedService, decision RouteDecision, requestedModel string, run AgentRunContext,
	params *schemas.ChatParameters, start time.Time, stream bool) {
	result, runErr := d.RunAgentConversation(r.Context(), run, stream, nil)
	status := "success"
	if runErr != nil {
		status = "failed"
		_ = d.FinishAgentRun(context.WithoutCancel(r.Context()), run, status, result, runErr)
		d.recordChainFailureWithProtocol(context.WithoutCancel(r.Context()), keyCtx, requestID, decision.Chain,
			nil, agentToolFailure(runErr), start, nil, usageSnapshot{}, stringOrDefault(decision.Protocol, ClientProtocolOpenAIChat))
		writeAgentAPIError(w, runErr)
		return
	}
	if status == "success" && result.Response == "" {
		status = "failed"
		runErr = errors.New("Agent returned an empty response.")
	}
	if err := d.FinishAgentRun(context.WithoutCancel(r.Context()), run, status, result, runErr); err != nil {
		d.Logger.Warn("finalize agent run failed", "run_id", run.RunID, "error", err)
	}
	if status != "success" {
		d.recordChainFailureWithProtocol(context.WithoutCancel(r.Context()), keyCtx, requestID, decision.Chain,
			nil, agentToolFailure(runErr), start, nil, usageSnapshot{}, stringOrDefault(decision.Protocol, ClientProtocolOpenAIChat))
		writeAgentAPIError(w, runErr)
		return
	}
	d.finalizeAgentToolUsage(r.Context(), keyCtx, requestID, svc, decision, result, start)
	if stream {
		d.writeAgentToolStream(w, requestedModel, requestID, result)
		return
	}
	d.writeAgentToolCompletion(w, requestedModel, requestID, result)
}

func (d Deps) finalizeAgentToolUsage(ctx context.Context, keyCtx *apiKeyContext, requestID uuid.UUID,
	svc resolvedService, decision RouteDecision, result DebugResult, start time.Time) {
	currency := result.Currency
	if currency == "" {
		if len(svc.Candidates) > 0 {
			currency = currencyOf(svc.Candidates[0])
		}
	}
	if currency == "" {
		currency = "USD"
	}
	store := usageStore{pool: d.Pool, fxRates: d.fxRatesSnapshot()}
	err := store.finalize(context.WithoutCancel(ctx), requestID, finalUsage{
		State: "success", StatusCode: intPtr(http.StatusOK), Provider: stringPtr(result.Provider),
		UpstreamModel: stringPtr(result.UpstreamModel), InputTokens: result.InputTokens,
		OutputTokens: result.OutputTokens, CachedTokens: result.CachedTokens, ReasoningTokens: result.ReasoningTokens,
		Protocol: stringOrDefault(decision.Protocol, ClientProtocolOpenAIChat), Cost: result.Cost,
		Currency: currency, FirstTokenMS: result.FirstTokenMS, TotalMS: result.TotalMS,
		UsageSource:  stringPtrNil("computed", result.InputTokens > 0 || result.OutputTokens > 0),
		AttemptTrail: attemptTrailFromRecords(nil),
	})
	if err != nil {
		d.Logger.Warn("finalize agent tool usage failed", "request_id", requestID, "error", err)
	}
	if keyCtx != nil {
		d.settleBudget(context.WithoutCancel(ctx), *keyCtx, requestID, result.Cost, currency)
	}
}

func (d Deps) writeAgentToolCompletion(w http.ResponseWriter, requestedModel string, requestID uuid.UUID, result DebugResult) {
	message := schemas.ChatMessage{Role: schemas.ChatMessageRoleAssistant, Content: agentTextContent(result.Response)}
	finish := "stop"
	response := chatCompletionResponse{
		ID: "chatcmpl-" + requestID.String(), Object: "chat.completion", Created: int(time.Now().Unix()),
		Model:   requestedModel,
		Choices: []chatCompletionChoice{{Index: 0, Message: &message, FinishReason: &finish}},
		Usage: chatCompletionUsage{
			PromptTokens: int(result.InputTokens), CompletionTokens: int(result.OutputTokens),
			TotalTokens: int(result.InputTokens + result.OutputTokens),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response)
}

func (d Deps) writeAgentToolStream(w http.ResponseWriter, requestedModel string, requestID uuid.UUID, result DebugResult) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		apiError(w, http.StatusInternalServerError, "internal_error", "The current connection does not support streaming responses.",
			apiErrorOptions{Reason: "streaming_unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keepalive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	content := result.Response
	first := chatStreamChunk{
		ID: "chatcmpl-" + requestID.String(), Object: "chat.completion.chunk", Created: int(time.Now().Unix()),
		Model:   requestedModel,
		Choices: []chatStreamChoice{{Index: 0, Delta: &schemas.ChatStreamResponseChoiceDelta{Content: &content}}},
	}
	if raw, err := json.Marshal(first); err != nil {
		d.Logger.Warn("marshal agent tool stream failed", "request_id", requestID, "error", err)
	} else if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
		return
	}
	flusher.Flush()
	final := chatStreamChunk{
		ID: first.ID, Object: first.Object, Created: first.Created, Model: requestedModel, Choices: []chatStreamChoice{},
		Usage: &chatCompletionUsage{
			PromptTokens: int(result.InputTokens), CompletionTokens: int(result.OutputTokens),
			TotalTokens: int(result.InputTokens + result.OutputTokens),
		},
	}
	if raw, err := json.Marshal(final); err == nil {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	flusher.Flush()
}

func agentToolFailure(err error) *schemas.BifrostError {
	message := "agent tool run failed"
	if err != nil {
		message = err.Error()
	}
	return &schemas.BifrostError{
		StatusCode: intPtr(http.StatusBadGateway),
		Type:       stringPtr("agent_tool_error"),
		Error:      &schemas.ErrorField{Message: message},
	}
}
