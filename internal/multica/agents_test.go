package multica_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// agentJSON is one agent of GET /api/agents of Multica v0.14.3
// (server/internal/handler/agent.go:58-146), with the fields that the
// client must never keep.
const agentJSON = `{"id":"a-1","workspace_id":"ws-1","runtime_id":"rt-1","runtime_bound":true,
"name":"Ingeniero","description":"Implementa","instructions":"SECRET-INSTRUCTIONS",
"system_instructions":"SECRET-SYSTEM","runtime_mode":"local","runtime_config":{"gateway":{"token":"***"}},
"custom_args":["--token=SECRET-ARG"],"mcp_config":{"servers":{"x":{"env":{"API_KEY":"SECRET-MCP"}}}},
"has_custom_env":true,"custom_env_key_count":2,"visibility":"private","permission_mode":"private",
"status":"idle","max_concurrent_tasks":1,"model":"claude-opus","owner_id":"u-9",
"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z","archived_at":null}`

func TestAgentsKeepsOnlyTheAllowList(t *testing.T) {
	_, c := wireServer(t, map[string]route{"GET /api/agents": {200, "[" + agentJSON + "]"}})
	got, err := c.Agents(context.Background(), "mul_x", "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	owner := "u-9"
	want := []multica.Agent{{ID: "a-1", Name: "Ingeniero", Description: "Implementa", Visibility: "private",
		RuntimeID: "rt-1", Model: "claude-opus", Status: "idle", OwnerID: owner}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("agents\n got %+v\nwant %+v", got, want)
	}
	if s := fmt.Sprintf("%#v", got); strings.Contains(s, "SECRET") {
		t.Fatalf("the client kept a secret: %s", s)
	}
}

func TestRuntimes(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/runtimes": {200, `[
{"id":"rt-1","name":"Claude (laptop)","custom_name":"Laptop de Ana","device_info":"host.local","metadata":{"k":"v"},"owner_id":"u-1"},
{"id":"rt-2","name":"Codex","custom_name":null}]`}})
	got, err := c.Runtimes(context.Background(), "mul_x", "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []multica.Runtime{{ID: "rt-1", Name: "Laptop de Ana"}, {ID: "rt-2", Name: "Codex"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runtimes\n got %+v\nwant %+v", got, want)
	}
	if w.header.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("X-Workspace-ID %q", w.header.Get("X-Workspace-ID"))
	}
}

// taskJSON is one run of GET /api/agents/{id}/tasks of Multica v0.14.3
// (agent.go:402-692), with fields that the client must never keep.
const taskJSON = `{"id":"t-1","agent_id":"a-1","runtime_id":"rt-1","issue_id":"i-1","workspace_id":"ws-1",
"remote_mcp_daemon_token":"SECRET-DAEMON","workspace_context":"SECRET-CONTEXT","auth_token":"SECRET-AUTH",
"trigger_comment_content":"SECRET-COMMENT","chat_message":"SECRET-CHAT","result":{"output":"SECRET-RESULT"},
"error":"SECRET-ERROR","initiator_email":"ana@example.com","status":"failed","priority":0,
"dispatched_at":"2026-12-08T10:00:00Z","started_at":"2026-12-08T10:00:05Z","completed_at":"2026-12-08T10:02:05-03:00",
"created_at":"2026-12-08T09:59:00Z","kind":"comment",
"attribution":{"source":"delegation","precise":true,
 "initiator":{"id":"u-1","name":"Ana","email":"ana@example.com","avatar_url":"x"},
 "originator":{"id":"u-2","name":"José","email":"jose@example.com"},
 "evidence":{"kind":"comment","ref_id":"c-1"},"delegated_from_task_id":"t-0","retry_of_task_id":"t-9"},
"usage":[{"provider":"anthropic","model":"opus","input_tokens":100,"output_tokens":20,"cache_read_tokens":5,"cache_write_tokens":1,"cost_usd_ticks":9}]}`

// taskServer answers GET /api/agents/{id}/tasks with a body and a next cursor.
type taskServer struct {
	mu   sync.Mutex
	uris []string
}

func newTaskServer(t *testing.T, status int, body, next string) (*taskServer, *multica.Client) {
	t.Helper()
	ts := &taskServer{}
	url := newRawServer(t, func(rw http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.uris = append(ts.uris, r.URL.RequestURI())
		ts.mu.Unlock()
		if next != "" {
			rw.Header().Set("X-Agent-Tasks-Next-Cursor", next)
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(body))
	})
	return ts, multica.New(url, nil, "test")
}

func TestAgentTasksKeepsOnlyTheAllowList(t *testing.T) {
	ts, c := newTaskServer(t, 200, "["+taskJSON+`,{"id":"t-2","agent_id":"a-1","status":"completed","restricted":true,
"created_at":"2026-12-08T09:00:00Z","started_at":null,"completed_at":null,"chat_session_id":""}]`,
		"2026-12-08T09:00:00Z|t-2")
	got, err := c.AgentTasks(context.Background(), "mul_x", "ws-1", "a-1", 200, "2026-12-09T00:00:00Z|ffffffff-ffff-ffff-ffff-ffffffffffff", true)
	if err != nil {
		t.Fatal(err)
	}
	want := multica.RunPage{
		Runs: []multica.Run{{
			ID: "t-1", AgentID: "a-1", IssueID: "i-1", Status: "failed",
			CreatedAt:   multica.Time{Time: time.Date(2026, 12, 8, 9, 59, 0, 0, time.UTC)},
			StartedAt:   multica.Time{Time: time.Date(2026, 12, 8, 10, 0, 5, 0, time.UTC)},
			CompletedAt: multica.Time{Time: time.Date(2026, 12, 8, 13, 2, 5, 0, time.UTC)},
			Attribution: &multica.Attribution{Source: "delegation",
				Initiator: &multica.Person{ID: "u-1", Name: "Ana"}, Originator: &multica.Person{ID: "u-2", Name: "José"},
				Evidence: &multica.Evidence{Kind: "comment"}, DelegatedFrom: "t-0"},
			Usage: []multica.Usage{{Model: "opus", InputTokens: 100, OutputTokens: 20, CacheReadTokens: 5, CacheWriteTokens: 1}},
		}, {
			ID: "t-2", AgentID: "a-1", Status: "completed", Restricted: true,
			CreatedAt: multica.Time{Time: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)},
		}},
		NextCursor: "2026-12-08T09:00:00Z|t-2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("page\n got %+v\nwant %+v", got, want)
	}
	if s := fmt.Sprintf("%#v %#v", got, *got.Runs[0].Attribution); strings.Contains(s, "SECRET") || strings.Contains(s, "@") {
		t.Fatalf("the client kept a secret or an email: %s", s)
	}
	wantURI := "/api/agents/a-1/tasks?before=2026-12-09T00%3A00%3A00Z%7Cffffffff-ffff-ffff-ffff-ffffffffffff&include_usage=true&limit=200"
	if ts.uris[0] != wantURI {
		t.Errorf("uri\n got %s\nwant %s", ts.uris[0], wantURI)
	}
}

func TestAgentTasksLastPage(t *testing.T) {
	ts, c := newTaskServer(t, 200, "[]", "")
	got, err := c.AgentTasks(context.Background(), "mul_x", "ws-1", "a-1", 50, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 0 || got.NextCursor != "" {
		t.Fatalf("page %+v", got)
	}
	if ts.uris[0] != "/api/agents/a-1/tasks?include_usage=true&limit=50" {
		t.Errorf("uri %s", ts.uris[0])
	}
}

func TestAgentTasksWithoutTokens(t *testing.T) {
	ts, c := newTaskServer(t, 200, "[]", "")
	if _, err := c.AgentTasks(context.Background(), "mul_x", "ws-1", "a-1", 50, "", false); err != nil {
		t.Fatal(err)
	}
	if ts.uris[0] != "/api/agents/a-1/tasks?limit=50" {
		t.Errorf("uri %s", ts.uris[0])
	}
}

func TestAgentTasksErrorHasNoID(t *testing.T) {
	_, c := newTaskServer(t, 403, `{"error":"you do not have access to this agent"}`, "")
	_, err := c.AgentTasks(context.Background(), "mul_x", "ws-1", "a-secret-id", 50, "", true)
	if multica.StatusOf(err) != 403 {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "a-secret-id") {
		t.Errorf("the error has the agent ID: %v", err)
	}
}
