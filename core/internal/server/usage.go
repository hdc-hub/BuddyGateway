package server

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>
static int bindText(sqlite3_stmt *s, int i, const char *v) {
    return sqlite3_bind_text(s,i,v,-1,SQLITE_TRANSIENT);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/protocol"
	"buddy-gateway/internal/upstream"
)

// Only accounting fields enter this database. One INSERT triggers the rollup in
// the same transaction. Pruning history never subtracts from cumulative totals.
const schema = `
PRAGMA busy_timeout=1200;
PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS calls(
 id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER, day TEXT, hour INTEGER,
 product TEXT, model TEXT, account TEXT, label TEXT, status INTEGER,
 input INTEGER, output INTEGER, cached INTEGER, first INTEGER, latency INTEGER,
 protocol TEXT DEFAULT '', method TEXT DEFAULT '', path TEXT DEFAULT '',
 stream INTEGER DEFAULT 0, error TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS call_time ON calls(ts);
CREATE INDEX IF NOT EXISTS call_day_id ON calls(day,id);
CREATE INDEX IF NOT EXISTS call_failed ON calls(day,id) WHERE status<200 OR status>=300;
CREATE INDEX IF NOT EXISTS call_status ON calls(status,id);
CREATE TABLE IF NOT EXISTS balances(day TEXT,account TEXT,remaining REAL,ts INTEGER,PRIMARY KEY(day,account));
CREATE TABLE IF NOT EXISTS usage(
 day TEXT,hour INTEGER,product TEXT,model TEXT,account TEXT,label TEXT,
 requests INTEGER,success INTEGER,input INTEGER,output INTEGER,cached INTEGER,
 first INTEGER,samples INTEGER,latency INTEGER,
 PRIMARY KEY(day,hour,product,model,account)
);
CREATE TRIGGER IF NOT EXISTS rollup AFTER INSERT ON calls BEGIN
 INSERT INTO usage VALUES(NEW.day,NEW.hour,NEW.product,NEW.model,NEW.account,NEW.label,
 1,NEW.status BETWEEN 200 AND 299,NEW.input,NEW.output,NEW.cached,NEW.first,NEW.first>0,NEW.latency)
 ON CONFLICT(day,hour,product,model,account) DO UPDATE SET
 label=excluded.label,requests=requests+1,success=success+excluded.success,
 input=input+excluded.input,output=output+excluded.output,cached=cached+excluded.cached,
 first=first+excluded.first,samples=samples+excluded.samples,latency=latency+excluded.latency;
END;`

type UsageDB struct {
	db           *C.sqlite3
	mu           sync.Mutex
	queue        chan protocol.LogEntry
	stop, done   chan struct{}
	retry        []protocol.LogEntry
	lastClean    string
	dropped      atomic.Int64
	unhealthy    atomic.Bool
	historyKey   string
	history      []usageRow
	balanceTimes map[string]int64
}

type statement struct{ p *C.sqlite3_stmt }

func (s statement) text(i int) string {
	return C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(s.p, C.int(i)))))
}
func (s statement) num(i int) int64 { return int64(C.sqlite3_column_int64(s.p, C.int(i))) }
func (u *UsageDB) failure() error   { return errors.New(C.GoString(C.sqlite3_errmsg(u.db))) }
func (u *UsageDB) exec(query string) error {
	q := C.CString(query)
	defer C.free(unsafe.Pointer(q))
	if C.sqlite3_exec(u.db, q, nil, nil, nil) != C.SQLITE_OK {
		return u.failure()
	}
	return nil
}
func (u *UsageDB) run(query string, visit func(statement), args ...any) error {
	q := C.CString(query)
	defer C.free(unsafe.Pointer(q))
	var st statement
	if C.sqlite3_prepare_v2(u.db, q, -1, &st.p, nil) != C.SQLITE_OK {
		return u.failure()
	}
	defer C.sqlite3_finalize(st.p)
	for i, v := range args {
		var rc C.int
		switch value := v.(type) {
		case string:
			c := C.CString(value)
			rc = C.bindText(st.p, C.int(i+1), c)
			C.free(unsafe.Pointer(c))
		case float64:
			rc = C.sqlite3_bind_double(st.p, C.int(i+1), C.double(value))
		case int64:
			rc = C.sqlite3_bind_int64(st.p, C.int(i+1), C.sqlite3_int64(value))
		case int:
			rc = C.sqlite3_bind_int64(st.p, C.int(i+1), C.sqlite3_int64(value))
		default:
			return fmt.Errorf("unsupported accounting field %T", v)
		}
		if rc != C.SQLITE_OK {
			return u.failure()
		}
	}
	for {
		switch C.sqlite3_step(st.p) {
		case C.SQLITE_ROW:
			if visit != nil {
				visit(st)
			}
		case C.SQLITE_DONE:
			return nil
		default:
			return u.failure()
		}
	}
}

func (l *LogRing) OpenUsage(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	f.Close()
	u := &UsageDB{queue: make(chan protocol.LogEntry, 4096), stop: make(chan struct{}), done: make(chan struct{})}
	c := C.CString(path)
	defer C.free(unsafe.Pointer(c))
	if C.sqlite3_open(c, &u.db) != C.SQLITE_OK {
		err := u.failure()
		C.sqlite3_close(u.db)
		return err
	}
	if err := u.exec(schema); err != nil {
		C.sqlite3_close(u.db)
		return err
	}
	if err := u.ensureCallsColumns(); err != nil {
		C.sqlite3_close(u.db)
		return err
	}
	if err := u.exec(`
CREATE TABLE IF NOT EXISTS openings(day TEXT,account TEXT,remaining REAL,PRIMARY KEY(day,account));
CREATE TABLE IF NOT EXISTS dispatch(day TEXT,hour INTEGER,product TEXT,model TEXT,account TEXT,attempts INTEGER,switches INTEGER,tracked INTEGER,PRIMARY KEY(day,hour,product,model,account));
CREATE TRIGGER IF NOT EXISTS dispatch_insert AFTER INSERT ON calls WHEN NEW.attempts>0 BEGIN
 INSERT INTO dispatch VALUES(NEW.day,NEW.hour,NEW.product,NEW.model,NEW.account,NEW.attempts,NEW.switchReason!='',1)
 ON CONFLICT(day,hour,product,model,account) DO UPDATE SET attempts=attempts+excluded.attempts,switches=switches+excluded.switches,tracked=tracked+1;
END;`); err != nil {
		C.sqlite3_close(u.db)
		return err
	}
	if err := u.migrateMetrics(); err != nil {
		C.sqlite3_close(u.db)
		return err
	}
	if err := u.run("SELECT sum(requests),sum(success),sum(input),sum(output) FROM usage", func(s statement) {
		l.TotalRequests.Store(s.num(0))
		l.SuccessRequests.Store(s.num(1))
		l.TotalPromptTok.Store(s.num(2))
		l.TotalOutputTok.Store(s.num(3))
	}); err != nil {
		C.sqlite3_close(u.db)
		return err
	}
	l.usage = u
	go u.worker()
	return nil
}

func (u *UsageDB) worker() {
	defer close(u.done)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-u.stop:
			return
		case <-tick.C:
			u.mu.Lock()
			u.unhealthy.Store(u.flush(time.Now()) != nil)
			u.mu.Unlock()
		}
	}
}
func (l *LogRing) CloseUsage() error {
	u := l.usage
	if u == nil {
		return nil
	}
	close(u.stop)
	<-u.done
	u.mu.Lock()
	defer u.mu.Unlock()
	defer C.sqlite3_close(u.db)
	for {
		if err := u.flush(time.Now()); err != nil {
			return err
		}
		if len(u.queue) == 0 {
			return nil
		}
	}
}

func (u *UsageDB) ensureCallsColumns() error {
	existing := map[string]bool{}
	if err := u.run("PRAGMA table_info(calls)", func(s statement) {
		existing[s.text(1)] = true
	}); err != nil {
		return err
	}
	additions := []struct {
		name string
		def  string
	}{
		{"protocol", "TEXT DEFAULT ''"},
		{"method", "TEXT DEFAULT ''"},
		{"path", "TEXT DEFAULT ''"},
		{"stream", "INTEGER DEFAULT 0"},
		{"error", "TEXT DEFAULT ''"},
		{"known", "INTEGER DEFAULT 0"},
		{"initial", "TEXT DEFAULT ''"},
		{"attempts", "INTEGER DEFAULT 0"},
		{"switchReason", "TEXT DEFAULT ''"},
		{"retryReason", "TEXT DEFAULT ''"},
		{"rounds", "INTEGER DEFAULT 0"},
		{"errorKind", "TEXT DEFAULT ''"},
	}
	for _, col := range additions {
		if existing[col.name] {
			continue
		}
		if err := u.exec("ALTER TABLE calls ADD COLUMN " + col.name + " " + col.def); err != nil {
			return err
		}
	}
	return nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (u *UsageDB) flush(now time.Time) error {
	day := now.Format(time.DateOnly)
	for n := len(u.queue); n > 0 && len(u.retry) < 4096; n-- {
		u.retry = append(u.retry, <-u.queue)
	}
	if len(u.retry) == 0 && day == u.lastClean {
		return nil
	}
	if err := u.exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = u.exec("ROLLBACK")
		}
	}()
	for _, e := range u.retry {
		t := time.UnixMilli(e.Timestamp)
		if t.Format(time.DateOnly) != day {
			u.historyKey = ""
		}
		if err := u.run(
			`INSERT INTO calls(ts,day,hour,product,model,account,label,status,input,output,cached,first,latency,protocol,method,path,stream,error,known,initial,attempts,switchReason,retryReason,rounds,errorKind)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			nil,
			e.Timestamp, t.Format(time.DateOnly), t.Hour(), e.Product, e.Model, e.AccountID, e.AccountLabel, e.Status,
			e.PromptTokens, e.OutputTokens, e.CachedTokens, e.FirstTokenMs, e.LatencyMs,
			e.Protocol, e.Method, e.Path, boolToInt(e.Stream), safeDiagnostic(e.Error, e.Status), boolToInt(e.UsageKnown), e.Initial, e.Attempts, e.SwitchReason, e.RetryReason, e.Rounds, e.ErrorKind,
		); err != nil {
			return err
		}
	}
	if day != u.lastClean {
		if err := u.run("DELETE FROM calls WHERE ts < ?", nil, now.AddDate(0, 0, -90).UnixMilli()); err != nil {
			return err
		}
	}
	if err := u.exec("COMMIT"); err != nil {
		return err
	}
	committed = true
	clear(u.retry)
	u.retry = u.retry[:0]
	u.lastClean = day
	return nil
}

func period(now time.Time, span string) (string, string, bool) {
	end := now.Format(time.DateOnly)
	switch span {
	case "today":
		return end, end, true
	case "yesterday":
		y := now.AddDate(0, 0, -1).Format(time.DateOnly)
		return y, y, true
	case "7d":
		return now.AddDate(0, 0, -6).Format(time.DateOnly), end, true
	case "30d":
		return now.AddDate(0, 0, -29).Format(time.DateOnly), end, true
	case "all":
		return "0001-01-01", end, true
	}
	return "", "", false
}

type usageRow struct {
	Attempts int64 `json:"attempts"`
	Switches int64 `json:"switches"`
	Tracked  int64 `json:"tracked"`

	Canceled int64  `json:"canceled"`
	Limited  int64  `json:"limited"`
	Missing  int64  `json:"missing"`
	Last     int64  `json:"last"`
	Slot     string `json:"slot"`
	Product  string `json:"product"`
	Model    string `json:"model"`
	Account  string `json:"account"`
	Label    string `json:"label"`
	Requests int64  `json:"requests"`
	Success  int64  `json:"success"`
	Input    int64  `json:"input"`
	Output   int64  `json:"output"`
	Cached   int64  `json:"cached"`
	First    int64  `json:"first"`
	Samples  int64  `json:"samples"`
	Latency  int64  `json:"latency"`
}
type callDetail struct {
	Initial      string `json:"initial"`
	Attempts     int64  `json:"attempts"`
	SwitchReason string `json:"switchReason"`
	RetryReason  string `json:"retryReason"`
	Rounds       int64  `json:"rounds"`
	ErrorKind    string `json:"errorKind"`

	Known     bool   `json:"known"`
	ID        int64  `json:"id"`
	Timestamp int64  `json:"timestamp"`
	Product   string `json:"product"`
	Model     string `json:"model"`
	Account   string `json:"account"`
	Label     string `json:"label"`
	Status    int64  `json:"status"`
	Input     int64  `json:"input"`
	Output    int64  `json:"output"`
	Cached    int64  `json:"cached"`
	First     int64  `json:"first"`
	Latency   int64  `json:"latency"`
	Protocol  string `json:"protocol"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Stream    bool   `json:"stream"`
	Error     string `json:"error,omitempty"`
}

func (u *UsageDB) report(span string, now time.Time, before int64, details, failedOnly bool) (any, error) {
	kind := ""
	if failedOnly {
		kind = "allErrors"
	}
	return u.query(span, now, before, details, kind)
}
func (u *UsageDB) query(span string, now time.Time, before int64, details bool, kind string) (any, error) {
	start, end, ok := period(now, span)
	if !ok {
		return nil, errors.New("invalid period")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.flush(now); err != nil {
		u.unhealthy.Store(true)
		return nil, err
	}
	if details {
		list := []callDetail{}
		if before <= 0 {
			before = 1<<63 - 1
		}
		filter := map[string]string{
			"allErrors": " AND (status < 200 OR status >= 300)",
			"failed":    " AND (status < 200 OR status >= 300) AND status NOT IN (499,429)",
			"success":   " AND status BETWEEN 200 AND 299",
			"canceled":  " AND status=499",
			"limited":   " AND (status=429 OR errorKind='limited')",
			"switched":  " AND switchReason!=''",
			"timeout":   " AND errorKind='timeout'",
			"quota":     " AND errorKind='quota'",
		}[kind]
		err := u.run("SELECT id,ts,product,model,account,label,status,input,output,cached,first,latency,coalesce(protocol,''),coalesce(method,''),coalesce(path,''),coalesce(stream,0),coalesce(error,''),known,initial,attempts,switchReason,retryReason,rounds,errorKind FROM calls WHERE day BETWEEN ? AND ? AND id<?"+filter+" ORDER BY id DESC LIMIT 51", func(s statement) {
			list = append(list, callDetail{
				ID: s.num(0), Timestamp: s.num(1), Product: s.text(2), Model: s.text(3),
				Account: s.text(4), Label: s.text(5), Status: s.num(6),
				Input: s.num(7), Output: s.num(8), Cached: s.num(9), First: s.num(10), Latency: s.num(11),
				Protocol: s.text(12), Method: s.text(13), Path: s.text(14), Stream: s.num(15) != 0, Error: safeDiagnostic(s.text(16), int(s.num(6))), Known: s.num(17) != 0, Initial: s.text(18), Attempts: s.num(19), SwitchReason: s.text(20), RetryReason: s.text(21), Rounds: s.num(22), ErrorKind: s.text(23),
			})
		}, start, end, before)
		return list, err
	}
	if span != "all" {
		slot := "u.day"
		if start == end {
			slot = "printf('%02d',u.hour)"
		}
		return u.aggregate(start, end, slot)
	}
	// Reuse closed periods; active traffic only re-reads today's hourly rows.
	if u.historyKey != end {
		old, err := u.aggregate(start, now.AddDate(0, 0, -1).Format(time.DateOnly), "u.day")
		if err != nil {
			return nil, err
		}
		u.history = old
		u.historyKey = end
	}
	today, err := u.aggregate(end, end, "u.day")
	return append(u.history[:len(u.history):len(u.history)], today...), err
}
func (u *UsageDB) aggregate(start, end, slot string) ([]usageRow, error) {
	rows := []usageRow{}
	err := u.run("SELECT "+slot+` AS bucket,product,model,account,max(label),sum(requests),sum(success),sum(input),sum(output),sum(cached),sum(first),sum(samples),sum(latency),coalesce(sum(canceled),0),coalesce(sum(limited),0),coalesce(sum(missing),0),coalesce(max(last),0),coalesce(sum(attempts),0),coalesce(sum(switches),0),coalesce(sum(tracked),0)
 FROM usage u LEFT JOIN dispatch USING(day,hour,product,model,account) LEFT JOIN metrics USING(day,hour,product,model,account) WHERE u.day BETWEEN ? AND ? GROUP BY bucket,product,model,account ORDER BY bucket`, func(s statement) {
		model := s.text(2)
		if s.text(1) == config.ProductQwenWork {
			if canonical := upstream.QwenResolveLegacyAlias(model); canonical != "" {
				model = canonical
			}
		}
		rows = append(rows, usageRow{Slot: s.text(0), Product: s.text(1), Model: model, Account: s.text(3), Label: s.text(4), Requests: s.num(5), Success: s.num(6), Input: s.num(7), Output: s.num(8), Cached: s.num(9), First: s.num(10), Samples: s.num(11), Latency: s.num(12), Canceled: s.num(13), Limited: s.num(14), Missing: s.num(15), Last: s.num(16), Attempts: s.num(17), Switches: s.num(18), Tracked: s.num(19)})
	}, start, end)
	return rows, err
}

func (u *UsageDB) migrateMetrics() error {
	var exists bool
	if err := u.run("SELECT 1 FROM sqlite_master WHERE type='trigger' AND name='metrics_insert'", func(statement) { exists = true }); err != nil || exists {
		return err
	}
	return u.exec(`BEGIN IMMEDIATE;
 UPDATE calls SET known=1 WHERE input>0 OR output>0;
 CREATE TABLE metrics(day TEXT,hour INTEGER,product TEXT,model TEXT,account TEXT,canceled INTEGER,limited INTEGER,missing INTEGER,last INTEGER,PRIMARY KEY(day,hour,product,model,account));
 INSERT INTO metrics SELECT day,hour,product,model,account,sum(status=499),sum(status=429),sum(known=0),max(ts) FROM calls GROUP BY day,hour,product,model,account;
 CREATE TRIGGER metrics_insert AFTER INSERT ON calls BEGIN
 INSERT INTO metrics VALUES(NEW.day,NEW.hour,NEW.product,NEW.model,NEW.account,NEW.status=499,NEW.status=429,NEW.known=0,NEW.ts)
 ON CONFLICT(day,hour,product,model,account) DO UPDATE SET
 canceled=canceled+excluded.canceled,limited=limited+excluded.limited,missing=missing+excluded.missing,last=max(last,excluded.last);
 END;
 COMMIT;`)
}

// Only allow status text and numeric provider codes into diagnostics.
var providerCode = regexp.MustCompile(`\(code ([0-9]{1,9})\)`)

func safeDiagnostic(raw string, status int) string {
	if raw == "" {
		return ""
	}
	if status == 429 {
		return "请求频率受限"
	}
	if status == 503 && strings.Contains(raw, "no active") {
		return "当前没有可用账号"
	}
	label := strings.ToLower(http.StatusText(status))
	if status == 499 {
		return "客户端中断或超时"
	}
	if label == "" {
		label = "request failed"
	}
	code := ""
	if m := providerCode.FindStringSubmatch(raw); len(m) > 0 {
		code = " (code " + m[1] + ")"
	}
	return fmt.Sprintf("upstream HTTP %d%s: %s", status, code, label)
}
func (l *LogRing) Warning() string {
	u := l.usage
	if u == nil {
		return "统计数据库不可用"
	}
	if n := u.dropped.Load(); n > 0 {
		return fmt.Sprintf("统计存储异常，本次运行有 %d 条记录未保存", n)
	}
	if u.unhealthy.Load() {
		return "统计写入失败，正在重试"
	}
	return ""
}

func (l *LogRing) CaptureBalances(accounts []config.Account) {
	u := l.usage
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.balanceTimes == nil {
		u.balanceTimes = map[string]int64{}
	}
	for _, a := range accounts {
		c := a.Credits
		if c.Remaining == nil || c.LastError != "" || c.Unlimited || c.UpdatedAt <= u.balanceTimes[a.ID] {
			continue
		}
		day := time.UnixMilli(c.UpdatedAt).Format(time.DateOnly)
		if err := u.run("INSERT OR IGNORE INTO openings VALUES(?,?,?)", nil, day, a.ID, *c.Remaining); err != nil {
			u.unhealthy.Store(true)
			return
		}
		err := u.run("INSERT INTO balances VALUES(?,?,?,?) ON CONFLICT(day,account) DO UPDATE SET remaining=excluded.remaining,ts=excluded.ts WHERE excluded.ts>ts", nil, day, a.ID, *c.Remaining, c.UpdatedAt)
		if err != nil {
			u.unhealthy.Store(true)
			return
		}
		u.balanceTimes[a.ID] = c.UpdatedAt
	}
}

type balance struct {
	Opening   *float64 `json:"opening,omitempty"`
	Day       string   `json:"day"`
	Account   string   `json:"account"`
	Remaining float64  `json:"remaining"`
}

func (a *AdminServer) balances(w http.ResponseWriter, r *http.Request) {
	l := a.Proxy.Logs
	if l.usage == nil {
		http.Error(w, "statistics unavailable", 503)
		return
	}
	l.CaptureBalances(a.Proxy.Router.Store.Accounts())
	u := l.usage
	u.mu.Lock()
	rows := []balance{}
	err := u.run("SELECT day,account,balances.remaining,openings.remaining FROM balances LEFT JOIN openings USING(day,account) ORDER BY day DESC", func(s statement) {
		b := balance{Day: s.text(0), Account: s.text(1), Remaining: float64(C.sqlite3_column_double(s.p, 2))}
		if C.sqlite3_column_type(s.p, 3) != C.SQLITE_NULL {
			x := float64(C.sqlite3_column_double(s.p, 3))
			b.Opening = &x
		}
		rows = append(rows, b)
	})
	u.mu.Unlock()
	if err != nil {
		http.Error(w, "statistics unavailable", 500)
		return
	}
	writeAdminJSON(w, 200, rows)
}

func (a *AdminServer) handleUsage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	l := a.Proxy.Logs
	if l.usage == nil {
		writeAdminJSON(w, 503, map[string]string{"error": "usage database unavailable"})
		return
	}
	kind := q.Get("filter")
	if q.Get("failed") == "1" {
		kind = "allErrors"
	}
	data, err := l.usage.query(q.Get("range"), time.Now(), before, q.Get("details") == "1", kind)
	if err != nil {
		writeAdminJSON(w, 500, map[string]string{"error": "usage read failed"})
		return
	}
	writeAdminJSON(w, 200, data)
}
