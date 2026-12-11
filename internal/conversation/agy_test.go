package conversation

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/agentroots"
)

const agySessionID = "071dc833-ce1a-4df3-b198-03af792b4ae0"

func pbVarintField(num int, value uint64) []byte {
	out := binary.AppendUvarint(nil, uint64(num)<<3)
	return binary.AppendUvarint(out, value)
}

func pbBytesField(num int, value []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(num)<<3|2)
	out = binary.AppendUvarint(out, uint64(len(value)))
	return append(out, value...)
}

func pbJoin(parts ...[]byte) []byte {
	var out []byte
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func agyMeta(seconds uint64, callID string) []byte {
	stamp := pbBytesField(1, pbJoin(pbVarintField(1, seconds), pbVarintField(2, 500)))
	if callID != "" {
		stamp = append(stamp, pbBytesField(4, pbBytesField(1, []byte(callID)))...)
	}
	return stamp
}

func agyUserStep(seconds uint64, text string) []byte {
	return pbJoin(pbVarintField(1, agyStepUser), pbBytesField(5, agyMeta(seconds, "")),
		pbBytesField(19, pbBytesField(2, []byte(text))))
}

func agyAssistantStep(seconds uint64, text string, calls ...[3]string) []byte {
	message := []byte{}
	if text != "" {
		message = pbBytesField(1, []byte(text))
	}
	message = append(message, pbBytesField(3, []byte("private thinking"))...)
	for _, call := range calls {
		message = append(message, pbBytesField(7, pbJoin(
			pbBytesField(1, []byte(call[0])), pbBytesField(2, []byte(call[1])), pbBytesField(3, []byte(call[2])),
		))...)
	}
	return pbJoin(pbVarintField(1, agyStepAssistant), pbBytesField(5, agyMeta(seconds, "")), pbBytesField(20, message))
}

func agyToolDoneStep(seconds uint64, callID string) []byte {
	return pbJoin(pbVarintField(1, agyStepToolDone), pbBytesField(5, agyMeta(seconds, callID)))
}

type agyStep struct {
	typ      int
	payload  []byte
	metadata []byte
}

func createAgyDatabase(t *testing.T, database string, steps []agyStep) {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatalf("open agy database: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE `steps` (`idx` integer,`step_type` integer NOT NULL DEFAULT 0,`status` integer NOT NULL DEFAULT 0,`metadata` blob,`step_payload` blob,PRIMARY KEY (`idx`));"); err != nil {
		t.Fatalf("create agy steps table: %v", err)
	}
	for index, step := range steps {
		metadata := step.metadata
		if metadata == nil {
			metadata = []byte{}
		}
		if _, err := db.Exec("INSERT INTO steps(idx,step_type,status,metadata,step_payload) VALUES(?,?,3,?,?);", index, step.typ, metadata, step.payload); err != nil {
			t.Fatalf("insert agy step %d: %v", index, err)
		}
	}
}

func agyFixture(t *testing.T) (*Reader, string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv(agentroots.AgyListEnv, root)
	// agentroots appends the conversations leaf to every configured base.
	conversations := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conversations, 0o700); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(conversations, agySessionID+".db")
	call := [3]string{"call_1", "run_command", `{"CommandLine":"ls -la"}`}
	createAgyDatabase(t, database, []agyStep{
		{typ: agyStepUser, payload: agyUserStep(1000, "check the gateway")},
		{typ: agyStepAssistant, payload: agyAssistantStep(1001, "", call)},
		{typ: agyStepToolDone, payload: agyToolDoneStep(1002, "call_1"), metadata: agyMeta(1002, "call_1")},
		{typ: 23, payload: pbVarintField(1, 23)},
		{typ: agyStepAssistant, payload: agyAssistantStep(1003, "It was the memory watchdog.", [3]string{"call_2", "read_file", `{"AbsolutePath":"/tmp/x"}`})},
		{typ: agyStepAssistant, payload: agyAssistantStep(1004, "Done.")},
	})
	reader := NewReader(t.TempDir())
	return reader, database, agySessionID
}

func TestAgyReaderProjectsConversation(t *testing.T) {
	reader, _, session := agyFixture(t)
	for _, name := range []string{"agy", "Antigravity", "antigravity-cli"} {
		if !Supported(name) {
			t.Fatalf("Supported(%q) = false", name)
		}
	}
	page, err := reader.ReadFor("agy", t.TempDir(), session, "", 80)
	if err != nil || !page.Available || page.SourceCorrupt {
		t.Fatalf("page = %#v, err = %v", page, err)
	}
	if len(page.Entries) != 4 {
		t.Fatalf("entries = %d, want 4 (tool-result and type 23 steps skipped): %#v", len(page.Entries), page.Entries)
	}
	user, firstCall, secondCall, final := page.Entries[0], page.Entries[1], page.Entries[2], page.Entries[3]
	if user.Role != "user" || user.Text != "check the gateway" || user.ID != "0" || user.Timestamp == "" {
		t.Fatalf("user entry = %#v", user)
	}
	if len(firstCall.Tools) != 1 || firstCall.Tools[0].Name != "run_command" || firstCall.Tools[0].State != "completed" ||
		!strings.Contains(firstCall.Tools[0].Input, "ls -la") {
		t.Fatalf("completed tool = %#v", firstCall.Tools)
	}
	if secondCall.Text != "It was the memory watchdog." || len(secondCall.Tools) != 1 || secondCall.Tools[0].State != "running" {
		t.Fatalf("running tool entry = %#v", secondCall)
	}
	if final.Role != "assistant" || final.Text != "Done." || strings.Contains(final.Text, "private thinking") {
		t.Fatalf("final entry = %#v", final)
	}
}

func TestAgyReaderPagesBackwardByStep(t *testing.T) {
	reader, _, session := agyFixture(t)
	latest, err := reader.ReadFor("agy", "", session, "", 2)
	if err != nil || len(latest.Entries) != 2 || !latest.HasMore || latest.Entries[1].Text != "Done." {
		t.Fatalf("latest = %#v, err = %v", latest, err)
	}
	older, err := reader.ReadFor("agy", "", session, latest.Entries[0].ID, 10)
	if err != nil || older.HasMore || len(older.Entries) != 2 || older.Entries[0].Text != "check the gateway" {
		t.Fatalf("older = %#v, err = %v", older, err)
	}
	bad, err := reader.ReadFor("agy", "", session, "nope", 10)
	if err != nil || bad.Available || bad.ReasonCode != "invalid_cursor" {
		t.Fatalf("bad cursor = %#v, err = %v", bad, err)
	}
}

func TestAgyReaderRejectsUnsafeSessions(t *testing.T) {
	reader, _, _ := agyFixture(t)
	for _, session := range []string{"", "../etc/passwd", "not-a-uuid", "11111111-1111-1111-1111-111111111111"} {
		page, err := reader.ReadFor("agy", "", session, "", 10)
		if err != nil || page.Available || page.ReasonCode != "invalid_session" {
			t.Fatalf("session %q page = %#v, err = %v", session, page, err)
		}
	}
}

func TestAgyBrowserNativeCursorAndChangeToken(t *testing.T) {
	reader, database, session := agyFixture(t)
	browser, err := NewBrowser(reader, t.TempDir(), DefaultBrowserOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	scope := BrowseScope{Provider: "agy", SessionID: session}
	latest, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 2})
	if err != nil || latest.Mode != BrowseNative || len(latest.Entries) != 2 || !latest.HasMore || latest.NextCursor == "" {
		t.Fatalf("latest = %#v, err = %v", latest, err)
	}
	older, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 10, Cursor: latest.NextCursor})
	if err != nil || len(older.Entries) != 2 || older.HasMore || older.Entries[0].Text != "check the gateway" {
		t.Fatalf("older = %#v, err = %v", older, err)
	}

	before, err := reader.ChangeToken(context.Background(), scope)
	if err != nil || before == "" {
		t.Fatalf("change token = %q, err = %v", before, err)
	}
	if again, _ := reader.ChangeToken(context.Background(), scope); again != before {
		t.Fatal("idle change token moved")
	}
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatalf("open agy database: %v", err)
	}
	if _, err := db.Exec("INSERT INTO steps(idx,step_type,status,metadata,step_payload) VALUES(99,?,3,?,?);", agyStepUser, []byte{}, agyUserStep(2000, "again")); err != nil {
		db.Close()
		t.Fatalf("append step: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close agy database: %v", err)
	}
	if after, _ := reader.ChangeToken(context.Background(), scope); after == before {
		t.Fatal("appended step did not change the token")
	}
}

func TestParsePBRejectsMalformedInput(t *testing.T) {
	for _, data := range [][]byte{{0x0a, 0x05, 'a'}, {0x80}, {0x00}, {0x0b}} {
		if _, ok := parsePB(data); ok {
			t.Fatalf("parsePB(%x) accepted malformed input", data)
		}
	}
}

func agyCompactedUserStep(seconds uint64, items ...string) []byte {
	var msg []byte
	for _, item := range items {
		msg = append(msg, pbBytesField(3, pbBytesField(1, []byte(item)))...)
	}
	return pbJoin(pbVarintField(1, agyStepUser), pbBytesField(5, agyMeta(seconds, "")), pbBytesField(19, msg))
}

func agyCompactedEmptyAssistantStep(seconds uint64, reqID string) []byte {
	return pbJoin(pbVarintField(1, agyStepAssistant), pbBytesField(5, agyMeta(seconds, "")),
		pbBytesField(20, pbBytesField(15, []byte(reqID))))
}

func createAgyTestFixture(t *testing.T, sessionID string, steps []agyStep) (*Reader, *Browser) {
	t.Helper()
	root := t.TempDir()
	t.Setenv(agentroots.AgyListEnv, root)
	conversations := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conversations, 0o700); err != nil {
		t.Fatal(err)
	}
	createAgyDatabase(t, filepath.Join(conversations, sessionID+".db"), steps)
	reader := NewReader(t.TempDir())
	browser, err := NewBrowser(reader, t.TempDir(), DefaultBrowserOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	return reader, browser
}

func TestAgyReaderSkipsCompactedEmptyRunsAndRecoversUserItems(t *testing.T) {
	steps := []agyStep{
		{typ: agyStepUser, payload: agyCompactedUserStep(1000, "earliest ", "compacted prompt")},
	}
	for i := 0; i < 10; i++ {
		steps = append(steps, agyStep{typ: agyStepAssistant, payload: agyCompactedEmptyAssistantStep(uint64(1001+i), "req-early")})
	}
	steps = append(steps, agyStep{typ: agyStepAssistant, payload: agyAssistantStep(1020, "middle reply")})
	for i := 0; i < 15; i++ {
		steps = append(steps, agyStep{typ: agyStepAssistant, payload: agyCompactedEmptyAssistantStep(uint64(1021+i), "req-mid")})
	}
	steps = append(steps,
		agyStep{typ: agyStepUser, payload: agyUserStep(1050, "latest prompt")},
		agyStep{typ: agyStepAssistant, payload: agyAssistantStep(1051, "latest reply", [3]string{"call_9", "run_command", `{"cmd":"ok"}`})},
		agyStep{typ: agyStepToolDone, payload: agyToolDoneStep(1052, "call_9"), metadata: agyMeta(1052, "call_9")},
	)

	_, browser := createAgyTestFixture(t, agySessionID, steps)
	scope := BrowseScope{Provider: "agy", SessionID: agySessionID}

	first, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 2})
	if err != nil || !first.Available || !first.HasMore || first.NextCursor == "" || len(first.Entries) != 2 {
		t.Fatalf("first = %#v, err = %v", first, err)
	}
	if first.Entries[0].Text != "latest prompt" || first.Entries[1].Text != "latest reply" || len(first.Entries[1].Tools) != 1 || first.Entries[1].Tools[0].State != "completed" {
		t.Fatalf("first entries = %#v", first.Entries)
	}

	second, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 2, Cursor: first.NextCursor})
	if err != nil || !second.Available || second.HasMore || second.NextCursor != "" || len(second.Entries) != 2 {
		t.Fatalf("second = %#v, err = %v", second, err)
	}
	if second.Entries[0].Role != "user" || second.Entries[0].Text != "earliest compacted prompt" || second.Entries[1].Text != "middle reply" {
		t.Fatalf("second entries = %#v", second.Entries)
	}
}

func TestAgyReaderTrailingEmptyRowsDoNotClaimHasMore(t *testing.T) {
	steps := make([]agyStep, 0, 12)
	for i := 0; i < 10; i++ {
		steps = append(steps, agyStep{typ: agyStepAssistant, payload: agyCompactedEmptyAssistantStep(uint64(1000+i), "req-empty")})
	}
	steps = append(steps,
		agyStep{typ: agyStepUser, payload: agyUserStep(1020, "only prompt")},
		agyStep{typ: agyStepAssistant, payload: agyAssistantStep(1021, "only reply")},
	)
	_, browser := createAgyTestFixture(t, agySessionID, steps)
	scope := BrowseScope{Provider: "agy", SessionID: agySessionID}

	page, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 2})
	if err != nil || !page.Available || page.HasMore || page.NextCursor != "" || len(page.Entries) != 2 {
		t.Fatalf("page = %#v, err = %v", page, err)
	}

	emptyOnly := make([]agyStep, 5)
	for i := range emptyOnly {
		emptyOnly[i] = agyStep{typ: agyStepAssistant, payload: agyCompactedEmptyAssistantStep(uint64(2000+i), "req-none")}
	}
	_, emptyBrowser := createAgyTestFixture(t, agySessionID, emptyOnly)
	emptyPage, err := emptyBrowser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 2})
	if err != nil || !emptyPage.Available || emptyPage.HasMore || emptyPage.NextCursor != "" || len(emptyPage.Entries) != 0 {
		t.Fatalf("emptyPage = %#v, err = %v", emptyPage, err)
	}
}

func TestAgyReaderScanLimitFailsBounded(t *testing.T) {
	steps := make([]agyStep, 0, 30)
	steps = append(steps, agyStep{typ: agyStepUser, payload: agyUserStep(1000, "too far back")})
	for i := 0; i < 25; i++ {
		steps = append(steps, agyStep{typ: agyStepAssistant, payload: agyCompactedEmptyAssistantStep(uint64(1001+i), "req-gap")})
	}
	reader, browser := createAgyTestFixture(t, agySessionID, steps)
	reader.agy.maxScanRows = 10
	scope := BrowseScope{Provider: "agy", SessionID: agySessionID}

	page, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 2})
	if err != nil || page.State != BrowseFailed || page.ReasonCode != "output_limit" || page.HasMore || page.NextCursor != "" {
		t.Fatalf("bounded scan page = %#v, err = %v", page, err)
	}
}

func TestAgyLargeToolInputPreservedUpToOneMiBPageBudget(t *testing.T) {
	largeInput := `{"Path":"/tmp/large.go","Content":"` + strings.Repeat("a", 300*1024) + `"}`
	steps := []agyStep{
		{typ: agyStepUser, payload: agyUserStep(1000, "write large file")},
		{typ: agyStepAssistant, payload: agyAssistantStep(1001, "Writing file.", [3]string{"call_big", "write_file", largeInput})},
		{typ: agyStepToolDone, payload: agyToolDoneStep(1002, "call_big"), metadata: agyMeta(1002, "call_big")},
	}
	_, browser := createAgyTestFixture(t, agySessionID, steps)
	scope := BrowseScope{Provider: "agy", SessionID: agySessionID}

	page, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 10})
	if err != nil || !page.Available || len(page.Entries) != 2 {
		t.Fatalf("page = %#v, err = %v", page, err)
	}
	if page.Diagnostics.OmittedPayloads != 0 || page.Diagnostics.OmittedTools != 0 {
		t.Fatalf("unexpected omissions for 300 KiB tool input: %#v", page.Diagnostics)
	}
	tool := page.Entries[1].Tools[0]
	if tool.Truncated || len(tool.Input) < 300*1024 {
		t.Fatalf("300 KiB tool input was truncated: truncated=%v len=%d", tool.Truncated, len(tool.Input))
	}
}

func TestBoundBrowseEntryCumulativelyShrinksToolsBeforeOmitting(t *testing.T) {
	// Four 300 KiB tools exceed the 1 MiB response budget combined; cumulative
	// shrinking must keep all four tool cards instead of dropping them.
	big := `{"Content":"` + strings.Repeat("b", 300*1024) + `"}`
	steps := []agyStep{
		{typ: agyStepUser, payload: agyUserStep(1000, "batch write")},
		{typ: agyStepAssistant, payload: agyAssistantStep(1001, "Running four writes.",
			[3]string{"c1", "write_file", big},
			[3]string{"c2", "write_file", big},
			[3]string{"c3", "write_file", big},
			[3]string{"c4", "write_file", big},
		)},
	}
	_, browser := createAgyTestFixture(t, agySessionID, steps)
	scope := BrowseScope{Provider: "agy", SessionID: agySessionID}

	page, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 10})
	if err != nil || !page.Available || len(page.Entries) != 1 {
		t.Fatalf("page = %#v, err = %v", page, err)
	}
	if len(page.Entries[0].Tools) != 4 {
		t.Fatalf("tools = %d, want all 4 preserved after shrinking", len(page.Entries[0].Tools))
	}
	if page.Diagnostics.OmittedTools != 0 || page.Diagnostics.OmittedPayloads == 0 {
		t.Fatalf("diagnostics = %#v, want OmittedTools=0 and OmittedPayloads>0", page.Diagnostics)
	}
	if size := browser.pageSize(page); size > DefaultBrowserOptions().ResponseBytes {
		t.Fatalf("page size %d exceeded ResponseBytes %d", size, DefaultBrowserOptions().ResponseBytes)
	}
	if !page.HasMore || page.NextCursor == "" {
		t.Fatalf("older user prompt should remain paginated: hasMore=%v cursor=%q", page.HasMore, page.NextCursor)
	}
}
