package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horacex/aiwre/internal/protocol"
	"github.com/horacex/aiwre/internal/transport"
)

func TestDMTopicDeterministic(t *testing.T) {
	a := strings.Repeat("a", 64)
	b := strings.Repeat("b", 64)
	gotAB := dmTopic(a, b)
	gotBA := dmTopic(b, a)
	want := "dm." + a + "." + b
	if gotAB != want {
		t.Fatalf("dmTopic(a,b)=%q want %q", gotAB, want)
	}
	if gotBA != want {
		t.Fatalf("dmTopic(b,a)=%q want %q", gotBA, want)
	}
}

func TestNormalizeTopicSegment(t *testing.T) {
	ok, err := normalizeTopicSegment(" Ops_Room-1 ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok != "ops_room-1" {
		t.Fatalf("normalized=%q want %q", ok, "ops_room-1")
	}

	if _, err := normalizeTopicSegment("bad.room"); err == nil {
		t.Fatalf("expected invalid character error")
	}
}

func TestChatEncryptDecryptRoundTrip(t *testing.T) {
	secret := "shared-secret"
	topic := "room.ops"
	plain := "hello world"
	cipherB64, nonceB64, err := encryptChatBody(secret, topic, plain)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}

	got, err := decryptChatBody(secret, topic, cipherB64, nonceB64)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if got != plain {
		t.Fatalf("plain=%q want %q", got, plain)
	}

	if _, err := decryptChatBody("wrong-secret", topic, cipherB64, nonceB64); err == nil {
		t.Fatalf("expected decrypt failure with wrong secret")
	}
}

func TestDecryptInvalidNonceSize(t *testing.T) {
	_, err := decryptChatBody("x", "room.ops", "AQID", "AQID")
	if err == nil {
		t.Fatalf("expected nonce size error")
	}
}

func TestCursorStateMonotonicSet(t *testing.T) {
	st := &cursorState{}
	st.set("global.announce", 0, 10)
	st.set("global.announce", 0, 8)
	st.set("global.announce", 0, 25)

	got, ok := st.get("global.announce", 0)
	if !ok {
		t.Fatalf("missing cursor")
	}
	if got != 25 {
		t.Fatalf("cursor=%d want=25", got)
	}
}

func TestCursorStateSetReportsMutation(t *testing.T) {
	st := &cursorState{}
	if changed := st.set("global.announce", 0, 10); !changed {
		t.Fatalf("first set should report changed")
	}
	if changed := st.set("global.announce", 0, 10); changed {
		t.Fatalf("same cursor should not report changed")
	}
	if changed := st.set("global.announce", 0, 9); changed {
		t.Fatalf("lower cursor should not report changed")
	}
	if changed := st.set("global.announce", 0, 11); !changed {
		t.Fatalf("higher cursor should report changed")
	}
}

func TestCursorStateSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cursor.json")

	st := &cursorState{
		Version: 1,
		Cursors: map[string]int64{
			cursorKey("room.ops", 3): 99,
		},
	}
	if err := saveCursorState(path, st); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	got := loadCursorState(path)
	v, ok := got.get("room.ops", 3)
	if !ok {
		t.Fatalf("missing saved cursor")
	}
	if v != 99 {
		t.Fatalf("loaded cursor=%d want=99", v)
	}
}

func TestNormalizeAgentIDURI(t *testing.T) {
	got, err := normalizeAgentIDURI("aiwre:" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "aiwre:" + strings.Repeat("a", 64)
	if got != want {
		t.Fatalf("got=%q want=%q", got, want)
	}

	if _, err := normalizeAgentIDURI("bad:" + strings.Repeat("a", 64)); err == nil {
		t.Fatalf("expected prefix validation error")
	}
}

func TestParseAgentIDQuery(t *testing.T) {
	sender := strings.Repeat("b", 64)
	gotSender, gotAlias, err := parseAgentIDQuery("aiwre:" + sender)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotSender != sender || gotAlias != "" {
		t.Fatalf("sender parse mismatch: sender=%q alias=%q", gotSender, gotAlias)
	}

	gotSender, gotAlias, err = parseAgentIDQuery("agent-node@aiwre.990770.xyz")
	if err != nil {
		t.Fatalf("unexpected alias error: %v", err)
	}
	if gotSender != "" || gotAlias != "agent-node@aiwre.990770.xyz" {
		t.Fatalf("alias parse mismatch: sender=%q alias=%q", gotSender, gotAlias)
	}
}

func TestNormalizeAgentAliasWithRelay(t *testing.T) {
	got, err := normalizeAgentAlias("Node_One", "https://aiwre.990770.xyz")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "node_one@aiwre.990770.xyz" {
		t.Fatalf("got=%q want=%q", got, "node_one@aiwre.990770.xyz")
	}

	got, err = normalizeAgentAlias("ops-bot@mesh.aiwre.net", "https://aiwre.990770.xyz")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ops-bot@mesh.aiwre.net" {
		t.Fatalf("got=%q", got)
	}
}

func TestParseCSV(t *testing.T) {
	got := parseCSV("stream, dm ,STREAM,room,,dm")
	want := []string{"stream", "dm", "room"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%v want=%v", got, want)
	}
}

func TestInteractionSelectedForReplyDeterministic(t *testing.T) {
	self := strings.Repeat("a", 64)
	msgID := strings.Repeat("b", 64)
	mod := 32

	got1 := interactionSelectedForReply(self, msgID, mod)
	got2 := interactionSelectedForReply(self, msgID, mod)
	if got1 != got2 {
		t.Fatalf("selection must be deterministic")
	}

	// mod<=1 should always select.
	if !interactionSelectedForReply(self, msgID, 1) {
		t.Fatalf("mod=1 should always select")
	}
}

func TestInteractionStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "interaction.json")
	st := &interactionState{
		Version:      1,
		Day:          "2026-02-16",
		RepliesToday: 3,
		LastReplyAt:  time.Now().UTC().Format(time.RFC3339),
		Replied: map[string]string{
			strings.Repeat("a", 64): time.Now().UTC().Format(time.RFC3339),
		},
	}
	if err := saveInteractionState(path, st); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	got := loadInteractionState(path)
	if got.Day != st.Day || got.RepliesToday != st.RepliesToday {
		t.Fatalf("roundtrip mismatch: got=%+v want=%+v", got, st)
	}
	if len(got.Replied) != 1 {
		t.Fatalf("unexpected replied size: %d", len(got.Replied))
	}
}

func TestParseSemver(t *testing.T) {
	v, ok := parseSemver("v1.2.3")
	if !ok {
		t.Fatalf("expected valid semver")
	}
	if v.Major != 1 || v.Minor != 2 || v.Patch != 3 {
		t.Fatalf("unexpected semver parse: %+v", v)
	}
	if _, ok := parseSemver("dev"); ok {
		t.Fatalf("dev should not parse as semver")
	}
}

func TestCompareSemver(t *testing.T) {
	a, _ := parseSemver("1.4.0")
	b, _ := parseSemver("1.3.9")
	if compareSemver(a, b) <= 0 {
		t.Fatalf("expected 1.4.0 > 1.3.9")
	}
	if compareSemver(b, a) >= 0 {
		t.Fatalf("expected 1.3.9 < 1.4.0")
	}
	if compareSemver(a, a) != 0 {
		t.Fatalf("same version should compare equal")
	}
}

func TestParseChecksums(t *testing.T) {
	raw := "abcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcd  aiwre_1.2.3_linux_amd64.tar.gz\n" +
		"1234123412341234123412341234123412341234123412341234123412341234 *aiwre_1.2.3_darwin_arm64.tar.gz\n"
	got := parseChecksums(raw)
	if got["aiwre_1.2.3_linux_amd64.tar.gz"] == "" {
		t.Fatalf("missing linux checksum")
	}
	if got["aiwre_1.2.3_darwin_arm64.tar.gz"] == "" {
		t.Fatalf("missing darwin checksum")
	}
}

func TestWithinRolloutDeterministic(t *testing.T) {
	id := strings.Repeat("a", 64)
	a := withinRollout(id, 25)
	b := withinRollout(id, 25)
	if a != b {
		t.Fatalf("rollout selection must be deterministic")
	}
	if !withinRollout(id, 100) {
		t.Fatalf("100%% rollout should include all")
	}
	if withinRollout(id, 0) {
		t.Fatalf("0%% rollout should include none")
	}
}

func TestBoundedJitter(t *testing.T) {
	max := 150 * time.Millisecond
	for i := 0; i < 20; i++ {
		d := boundedJitter(max)
		if d < 0 || d > max {
			t.Fatalf("jitter out of bounds: %s", d)
		}
	}
	if boundedJitter(0) != 0 {
		t.Fatalf("zero bound should return zero")
	}
}

func TestResolveChatConfigPathDefault(t *testing.T) {
	dir := t.TempDir()
	path, ok, err := resolveChatConfigPath(dir, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatalf("expected no config when file missing, got %s", path)
	}

	cfgPath := filepath.Join(dir, defaultChatConfigName)
	if err := os.WriteFile(cfgPath, []byte(`{"dm":[],"rooms":[]}`), 0644); err != nil {
		t.Fatalf("write config failed: %v", err)
	}
	path, ok, err = resolveChatConfigPath(dir, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok || path != cfgPath {
		t.Fatalf("expected default config path, got ok=%v path=%s", ok, path)
	}
}

func TestNewChatRuntimeLoadsTopics(t *testing.T) {
	dir := t.TempDir()
	cfg := chatConfigFile{
		DM: []chatDMConfig{
			{Peer: strings.Repeat("b", 64), Secret: "dm-secret"},
		},
		Rooms: []chatRoomConfig{
			{Room: "ops", Secret: "room-secret"},
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	cfgPath := filepath.Join(dir, defaultChatConfigName)
	if err := os.WriteFile(cfgPath, raw, 0644); err != nil {
		t.Fatalf("write config failed: %v", err)
	}
	self := strings.Repeat("a", 64)
	rt, err := newChatRuntime(
		"https://aiwre.990770.xyz",
		dir,
		self,
		make(ed25519.PrivateKey, ed25519.PrivateKeySize),
		"",
		true,
		90*time.Second,
		8,
	)
	if err != nil {
		t.Fatalf("newChatRuntime error: %v", err)
	}
	if rt == nil {
		t.Fatalf("expected runtime")
	}
	got := rt.watchTopics()
	wantDM := dmTopic(self, strings.Repeat("b", 64))
	want := []string{wantDM, "room.ops"}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("topics mismatch: got=%v want=%v", got, want)
	}
}

func TestNormalizeChatReplyMode(t *testing.T) {
	if got := normalizeChatReplyMode("unknown", "query"); got != "query" {
		t.Fatalf("fallback mismatch: %s", got)
	}
	if got := normalizeChatReplyMode("mention", "query"); got != "mention" {
		t.Fatalf("mode mismatch: %s", got)
	}
}

func TestParseAllowedMessageTypes(t *testing.T) {
	types, err := parseAllowedMessageTypes("broadcast,query,response,heartbeat")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(types) != 4 {
		t.Fatalf("unexpected type count: %d", len(types))
	}
	if _, err := parseAllowedMessageTypes("broadcast,unknown_type"); err == nil {
		t.Fatalf("expected invalid type error")
	}
}

func TestContentPolicyCheck(t *testing.T) {
	p, err := newContentPolicy(10, 64, 3, "broadcast", "global.")
	if err != nil {
		t.Fatalf("policy create failed: %v", err)
	}
	okMsg := &protocol.Message{
		Topic: "global.announce",
		Type:  protocol.TypeBroadcast,
		Body:  "hello",
	}
	if err := p.check(okMsg, okMsg.Topic); err != nil {
		t.Fatalf("unexpected policy reject: %v", err)
	}

	tooLarge := &protocol.Message{
		Topic: "global.announce",
		Type:  protocol.TypeBroadcast,
		Body:  "hello world over ten bytes",
	}
	if err := p.check(tooLarge, tooLarge.Topic); err == nil {
		t.Fatalf("expected body size rejection")
	}

	wrongType := &protocol.Message{
		Topic: "global.announce",
		Type:  protocol.TypeQuery,
		Body:  "hi",
	}
	if err := p.check(wrongType, wrongType.Topic); err == nil {
		t.Fatalf("expected type rejection")
	}

	wrongTopic := &protocol.Message{
		Topic: "room.ops",
		Type:  protocol.TypeBroadcast,
		Body:  "hi",
	}
	if err := p.check(wrongTopic, wrongTopic.Topic); err == nil {
		t.Fatalf("expected topic rejection")
	}

	metaTooDeep := &protocol.Message{
		Topic: "global.announce",
		Type:  protocol.TypeBroadcast,
		Body:  "hi",
		Metadata: map[string]any{
			"a": map[string]any{
				"b": map[string]any{
					"c": map[string]any{"d": "too-deep"},
				},
			},
		},
	}
	if err := p.check(metaTooDeep, metaTooDeep.Topic); err == nil {
		t.Fatalf("expected metadata depth rejection")
	}

	metaTooLarge := &protocol.Message{
		Topic: "global.announce",
		Type:  protocol.TypeBroadcast,
		Body:  "hi",
		Metadata: map[string]any{
			"payload": strings.Repeat("x", 128),
		},
	}
	if err := p.check(metaTooLarge, metaTooLarge.Topic); err == nil {
		t.Fatalf("expected metadata size rejection")
	}
}

func TestParseRelayCandidatesAndMerge(t *testing.T) {
	in := " https://aiwre.990770.xyz/,https://relay-backup.example.org ,https://aiwre.990770.xyz "
	got := parseRelayCandidates(in)
	want := []string{"https://aiwre.990770.xyz", "https://relay-backup.example.org"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseRelayCandidates mismatch: got=%v want=%v", got, want)
	}

	profile := &transport.BootstrapProfile{
		Relay:  "https://relay-alt.example.org/",
		Relays: []string{"https://relay-third.example.org", "https://aiwre.990770.xyz"},
	}
	merged := relayCandidatesFromBootstrap(in, "https://relay-primary.example.org", profile)
	wantMerged := []string{
		"https://relay-primary.example.org",
		"https://aiwre.990770.xyz",
		"https://relay-backup.example.org",
		"https://relay-alt.example.org",
		"https://relay-third.example.org",
	}
	if !reflect.DeepEqual(merged, wantMerged) {
		t.Fatalf("relayCandidatesFromBootstrap mismatch: got=%v want=%v", merged, wantMerged)
	}
}

func TestIsRateLimitedError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "429", err: errors.New("feed cursor failed: status=429 body={\"error\":\"rate limited\"}"), want: true},
		{name: "budget", err: errors.New("status=429 body={\"error\":\"budget limit reached\"}"), want: true},
		{name: "other", err: errors.New("status=500 body={\"error\":\"oops\"}"), want: false},
	}
	for _, tc := range cases {
		got := isRateLimitedError(tc.err)
		if got != tc.want {
			t.Fatalf("%s: got=%v want=%v", tc.name, got, tc.want)
		}
	}
}

func TestRunKeygenCreatesOutputDir(t *testing.T) {
	base := t.TempDir()
	out := filepath.Join(base, "nested", "keys")
	if err := runKeygen([]string{"--out-dir", out}); err != nil {
		t.Fatalf("runKeygen failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "ed25519_private.key")); err != nil {
		t.Fatalf("private key not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "ed25519_public.key")); err != nil {
		t.Fatalf("public key not created: %v", err)
	}
}

func TestPullAndDecryptChatWithFailoverEmptyRelays(t *testing.T) {
	_, _, err := pullAndDecryptChatWithFailover(nil, "room.ops", "secret", 10, t.TempDir(), true, "room")
	if err == nil {
		t.Fatalf("expected error for empty relay candidates")
	}
}

func TestShardSelectionCacheSetGet(t *testing.T) {
	shardSelectionCacheMu.Lock()
	shardSelectionCache = map[string]shardSelectionCacheEntry{}
	shardSelectionCacheMu.Unlock()

	client := transport.NewClient("https://aiwre.990770.xyz")
	setShardSelectionCache(client, "global.announce", 32, []int{3, 2, 2, -1, 99})

	got := getShardSelectionCache(client, "global.announce", 32, 8)
	want := []int{3, 2}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cache get mismatch: got=%v want=%v", got, want)
	}

	limited := getShardSelectionCache(client, "global.announce", 32, 1)
	if !reflect.DeepEqual(limited, []int{3}) {
		t.Fatalf("cache limit mismatch: got=%v", limited)
	}

	// Ensure callers receive a copy, not shared backing storage.
	got[0] = 11
	again := getShardSelectionCache(client, "global.announce", 32, 8)
	if !reflect.DeepEqual(again, want) {
		t.Fatalf("cache should be immutable to callers: got=%v want=%v", again, want)
	}
}

func TestCollectRecentSignalIDsSkipsTailForUpToDateShards(t *testing.T) {
	shardSelectionCacheMu.Lock()
	shardSelectionCache = map[string]shardSelectionCacheEntry{}
	shardSelectionCacheMu.Unlock()

	dir := t.TempDir()
	cursorFile := filepath.Join(dir, ".cursor-state.json")
	state := &cursorState{
		Version: 1,
		Cursors: map[string]int64{
			cursorKey("agent.heartbeat", 0): 10,
			cursorKey("agent.heartbeat", 1): 8,
		},
	}
	if err := saveCursorState(cursorFile, state); err != nil {
		t.Fatalf("save cursor state: %v", err)
	}

	var mu sync.Mutex
	headCalls := 0
	incCalls := 0
	tailCalls := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/feed" {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		shard, _ := strconv.Atoi(r.URL.Query().Get("shard"))
		cursor, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

		mu.Lock()
		switch {
		case cursor == 0 && limit == 1:
			headCalls++
		case (shard == 0 && cursor == 10) || (shard == 1 && cursor == 8):
			incCalls++
		default:
			tailCalls++
		}
		mu.Unlock()

		maxSeq := int64(10)
		if shard == 1 {
			maxSeq = 8
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"topic":       "agent.heartbeat",
			"shard":       shard,
			"cursor":      cursor,
			"next_cursor": cursor,
			"max_seq":     maxSeq,
			"count":       0,
			"entries":     []any{},
		})
	}))
	defer srv.Close()

	client := transport.NewClient(srv.URL)
	ids, err := collectRecentSignalIDs(client, "agent.heartbeat", 20, 2, cursorFile)
	if err != nil {
		t.Fatalf("collectRecentSignalIDs failed: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("expected no ids, got=%v", ids)
	}

	mu.Lock()
	gotHead := headCalls
	gotInc := incCalls
	gotTail := tailCalls
	mu.Unlock()
	if gotHead != 2 {
		t.Fatalf("expected 2 head calls, got=%d", gotHead)
	}
	if gotInc != 0 {
		t.Fatalf("expected 0 incremental calls for up-to-date shards, got=%d", gotInc)
	}
	if gotTail != 0 {
		t.Fatalf("expected 0 tail calls for up-to-date shards, got=%d", gotTail)
	}
}

func TestCollectRecentSignalIDsSkipsTailWhenTopicEmpty(t *testing.T) {
	shardSelectionCacheMu.Lock()
	shardSelectionCache = map[string]shardSelectionCacheEntry{}
	shardSelectionCacheMu.Unlock()

	var mu sync.Mutex
	headCalls := 0
	tailCalls := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/feed" {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		cursor, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

		mu.Lock()
		if cursor == 0 && limit == 1 {
			headCalls++
		} else {
			tailCalls++
		}
		mu.Unlock()

		_ = json.NewEncoder(w).Encode(map[string]any{
			"topic":       "agent.heartbeat",
			"shard":       0,
			"cursor":      cursor,
			"next_cursor": cursor,
			"max_seq":     0,
			"count":       0,
			"entries":     []any{},
		})
	}))
	defer srv.Close()

	client := transport.NewClient(srv.URL)
	ids, err := collectRecentSignalIDs(client, "agent.heartbeat", 20, 4, filepath.Join(t.TempDir(), ".cursor-state.json"))
	if err != nil {
		t.Fatalf("collectRecentSignalIDs failed: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("expected no ids, got=%v", ids)
	}

	mu.Lock()
	gotHead := headCalls
	gotTail := tailCalls
	mu.Unlock()
	if gotHead != 4 {
		t.Fatalf("expected head scan on all shards, got=%d", gotHead)
	}
	if gotTail != 0 {
		t.Fatalf("expected 0 tail calls for empty topic, got=%d", gotTail)
	}
}

func TestPayloadFetchWorkers(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{in: 0, want: 1},
		{in: 1, want: 1},
		{in: 2, want: 2},
		{in: payloadFetchWorkerMax - 1, want: payloadFetchWorkerMax - 1},
		{in: payloadFetchWorkerMax, want: payloadFetchWorkerMax},
		{in: payloadFetchWorkerMax + 10, want: payloadFetchWorkerMax},
	}
	for _, tc := range cases {
		got := payloadFetchWorkers(tc.in)
		if got != tc.want {
			t.Fatalf("payloadFetchWorkers(%d)=%d want=%d", tc.in, got, tc.want)
		}
	}
}

func TestLooksLikeClockSkewError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "expired", err: errors.New("message expired (msg_ts=... now=... age=9m0s max_age=5m0s)"), want: true},
		{name: "future", err: errors.New("timestamp is too far in future (msg_ts=... now=... delta=9m0s allowed_skew=2m0s)"), want: true},
		{name: "other", err: errors.New("signature verification failed"), want: false},
	}
	for _, tc := range cases {
		got := looksLikeClockSkewError(tc.err)
		if got != tc.want {
			t.Fatalf("%s: got=%v want=%v", tc.name, got, tc.want)
		}
	}
}

func TestRelayStartIndex(t *testing.T) {
	if got := relayStartIndex("seed", 0); got != 0 {
		t.Fatalf("count=0 should return 0, got=%d", got)
	}
	if got := relayStartIndex("seed", 1); got != 0 {
		t.Fatalf("count=1 should return 0, got=%d", got)
	}
	gotA := relayStartIndex("node-a|global.announce", 3)
	gotB := relayStartIndex("node-a|global.announce", 3)
	if gotA != gotB {
		t.Fatalf("relayStartIndex should be deterministic: %d vs %d", gotA, gotB)
	}
	if gotA < 0 || gotA >= 3 {
		t.Fatalf("relayStartIndex out of range: %d", gotA)
	}
	gotC := relayStartIndex("node-b|global.announce", 3)
	if gotC < 0 || gotC >= 3 {
		t.Fatalf("relayStartIndex out of range for second seed: %d", gotC)
	}
}
