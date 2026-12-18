package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 小尾巴二：courses/course_sections 增量同步与保留清理测试。

func TestSyncV2OldCourseWritesProduceChanges(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	student := syncV2Student(syncV2OwnerA, syncV2LearnerA)

	// 旧端点写教材：两次保存产生递增版本与 upsert 变更。
	course := Course{ID: "tail-course-1", Name: "人教版英语", SortOrder: 1}
	if rec := syncV2Do(t, mux, parent, "POST", "/api/courses", course); rec.Code != 200 {
		t.Fatalf("POST /api/courses -> %d %s", rec.Code, rec.Body.String())
	}
	course.Name = "人教版英语（修订）"
	if rec := syncV2Do(t, mux, parent, "POST", "/api/courses", course); rec.Code != 200 {
		t.Fatalf("POST /api/courses again -> %d %s", rec.Code, rec.Body.String())
	}
	// 册次经旧端点保存。
	section := CourseSection{ID: "tail-sec-1", CourseID: course.ID, Name: "三年级上册", SortOrder: 1}
	if rec := syncV2Do(t, mux, parent, "POST", "/api/course-sections", section); rec.Code != 200 {
		t.Fatalf("POST /api/course-sections -> %d %s", rec.Code, rec.Body.String())
	}
	// 建卡与两名学员的 attempts，供学生可见性对照。
	if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("tail-card-1", "apple")); rec.Code != 201 {
		t.Fatalf("POST /api/cards -> %d %s", rec.Code, rec.Body.String())
	}
	for _, att := range []Attempt{
		syncV2Attempt("tail-att-a", "tail-card-1", syncV2LearnerA, "apple"),
		syncV2Attempt("tail-att-b", "tail-card-1", syncV2LearnerB, "apple"),
	} {
		if rec := syncV2Do(t, mux, parent, "POST", "/api/attempts", att); rec.Code != 200 {
			t.Fatalf("POST /api/attempts %s -> %d %s", att.ID, rec.Code, rec.Body.String())
		}
	}

	resp := syncV2GetChanges(t, mux, parent, "")
	items := syncV2ChangesFor(resp, "courses", "tail-course-1")
	if len(items) != 2 || items[0].Version != 1 || items[1].Version != 2 || items[0].Op != "upsert" || items[1].Op != "upsert" {
		t.Fatalf("course changes = %+v", items)
	}
	var gotCourse Course
	if err := json.Unmarshal(items[1].Body, &gotCourse); err != nil || gotCourse.Name != "人教版英语（修订）" || gotCourse.Deleted {
		t.Fatalf("course change body = %s err=%v", items[1].Body, err)
	}
	items = syncV2ChangesFor(resp, "course_sections", "tail-sec-1")
	if len(items) != 1 || items[0].Version != 1 || items[0].Op != "upsert" {
		t.Fatalf("section changes = %+v", items)
	}
	var gotSection CourseSection
	if err := json.Unmarshal(items[0].Body, &gotSection); err != nil || gotSection.CourseID != "tail-course-1" {
		t.Fatalf("section change body = %s err=%v", items[0].Body, err)
	}

	// 学生可见课程/册次变更，但 attempts 仍只见本人。
	sresp := syncV2GetChanges(t, mux, student, "")
	if got := syncV2ChangesFor(sresp, "courses", "tail-course-1"); len(got) != 2 {
		t.Fatalf("student course changes = %+v", got)
	}
	if got := syncV2ChangesFor(sresp, "course_sections", "tail-sec-1"); len(got) != 1 {
		t.Fatalf("student section changes = %+v", got)
	}
	if got := syncV2ChangesFor(sresp, "attempts", "tail-att-a"); len(got) != 1 {
		t.Fatalf("student own attempt changes = %+v", got)
	}
	if got := syncV2ChangesFor(sresp, "attempts", "tail-att-b"); len(got) != 0 {
		t.Fatalf("student leaked other learner attempt = %+v", got)
	}

	// 旧端点软删教材（body.deleted=true）：教材递增版本且 op=delete，
	// 同事务级联软删册次（册次亦 op=delete、版本递增）。
	deleted := course
	deleted.Deleted = true
	if rec := syncV2Do(t, mux, parent, "POST", "/api/courses", deleted); rec.Code != 200 {
		t.Fatalf("POST deleted course -> %d %s", rec.Code, rec.Body.String())
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	items = syncV2ChangesFor(resp, "courses", "tail-course-1")
	if len(items) != 3 || items[2].Version != 3 || items[2].Op != "delete" {
		t.Fatalf("course soft-delete changes = %+v", items)
	}
	var deletedCourse Course
	if err := json.Unmarshal(items[2].Body, &deletedCourse); err != nil || !deletedCourse.Deleted {
		t.Fatalf("course delete body = %s err=%v", items[2].Body, err)
	}
	items = syncV2ChangesFor(resp, "course_sections", "tail-sec-1")
	if len(items) != 2 || items[1].Version != 2 || items[1].Op != "delete" {
		t.Fatalf("cascaded section delete changes = %+v", items)
	}
}

func TestSyncV2MutationsCoursesCASReceiptsAndDelete(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	student := syncV2Student(syncV2OwnerA, syncV2LearnerA)

	tailCourse := func(id, name string) Course {
		return Course{ID: id, Name: name, SortOrder: 1}
	}

	// 无版本行基线 0：新建教材 mutation 成功且版本为 1。
	mNew := syncV2MutationMap("tail-cm1", "courses", "tail-mut-course", 0, "upsert", tailCourse("tail-mut-course", "新概念"))
	results := syncV2PostMutations(t, mux, parent, []any{mNew})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 1 {
		t.Fatalf("course create mutation = %+v", results)
	}
	// 回执重放：同 mutationId + 同 digest 返回同一结果，不重复递增版本。
	results = syncV2PostMutations(t, mux, parent, []any{mNew})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 1 {
		t.Fatalf("course create replay = %+v", results)
	}
	resp := syncV2GetChanges(t, mux, parent, "")
	if items := syncV2ChangesFor(resp, "courses", "tail-mut-course"); len(items) != 1 {
		t.Fatalf("course changes after replay = %+v", items)
	}
	// 异 digest：同 mutationId 不同内容被拒绝，原记录不变。
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-cm1", "courses", "tail-mut-course", 1, "upsert", tailCourse("tail-mut-course", "篡改")),
	})
	if len(results) != 1 || results[0].Status == "ok" {
		t.Fatalf("course digest mismatch should be rejected = %+v", results)
	}
	var stored Course
	if err := s.scope(syncV2OwnerA).getUserRecord("courses", "tail-mut-course", &stored); err != nil || stored.Name != "新概念" {
		t.Fatalf("stored course after digest abuse = %+v err=%v", stored, err)
	}
	// CAS 冲突：基线不匹配返回服务端版本与记录。
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-cm2", "courses", "tail-mut-course", 7, "upsert", tailCourse("tail-mut-course", "剑桥")),
	})
	if len(results) != 1 || results[0].Status != "conflict" || results[0].ServerVersion != 1 {
		t.Fatalf("course CAS conflict = %+v", results)
	}
	var serverCourse Course
	if err := json.Unmarshal(results[0].ServerRecord, &serverCourse); err != nil || serverCourse.Name != "新概念" {
		t.Fatalf("course conflict serverRecord = %+v err=%v", serverCourse, err)
	}
	// 正确基线推进版本。
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-cm3", "courses", "tail-mut-course", 1, "upsert", tailCourse("tail-mut-course", "剑桥")),
	})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 2 {
		t.Fatalf("course CAS next = %+v", results)
	}

	// 册次 mutation：upsert 基线 0 成功；归属教材不存在时 invalid。
	sec := CourseSection{ID: "tail-mut-sec", CourseID: "tail-mut-course", Name: "第一册"}
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-sm1", "course_sections", "tail-mut-sec", 0, "upsert", sec),
	})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 1 {
		t.Fatalf("section create mutation = %+v", results)
	}
	orphan := CourseSection{ID: "tail-orphan-sec", CourseID: "no-such-course", Name: "孤儿册次"}
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-sm2", "course_sections", "tail-orphan-sec", 0, "upsert", orphan),
	})
	if len(results) != 1 || results[0].Status != "invalid" {
		t.Fatalf("orphan section mutation = %+v", results)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='course_sections' AND id='tail-orphan-sec'", syncV2OwnerA); n != 0 {
		t.Fatalf("orphan section was stored")
	}

	// 学生 mutations 写课程/册次被拒（仅可见、仅本人 attempts 可写）。
	results = syncV2PostMutations(t, mux, student, []any{
		syncV2MutationMap("tail-stu1", "courses", "tail-mut-course", 2, "upsert", tailCourse("tail-mut-course", "学生改名")),
	})
	if len(results) != 1 || results[0].Status != "forbidden" {
		t.Fatalf("student course mutation = %+v", results)
	}
	results = syncV2PostMutations(t, mux, student, []any{
		syncV2MutationMap("tail-stu2", "course_sections", "tail-mut-sec", 1, "upsert", sec),
	})
	if len(results) != 1 || results[0].Status != "forbidden" {
		t.Fatalf("student section mutation = %+v", results)
	}

	// 带 body 的 op=delete：body.deleted=true 落软删行，op=delete，版本递增；
	// 级联软删其下册次。
	delCourse := tailCourse("tail-mut-course", "剑桥")
	delCourse.Deleted = true
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-cm4", "courses", "tail-mut-course", 2, "delete", delCourse),
	})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 3 || results[0].Op != "delete" {
		t.Fatalf("course delete-with-body = %+v", results)
	}
	var deletedStored Course
	if err := s.scope(syncV2OwnerA).getUserRecord("courses", "tail-mut-course", &deletedStored); err != nil || !deletedStored.Deleted {
		t.Fatalf("soft-deleted course row = %+v err=%v", deletedStored, err)
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	items := syncV2ChangesFor(resp, "course_sections", "tail-mut-sec")
	if len(items) != 2 || items[1].Op != "delete" || items[1].Version != 2 {
		t.Fatalf("cascaded section changes after course mutation delete = %+v", items)
	}

	// 无 body 的 op=delete（硬删除）：删行并产生 tombstone（空 body 的 delete 变更）。
	results = syncV2PostMutations(t, mux, parent, []any{
		syncV2MutationMap("tail-sm3", "course_sections", "tail-mut-sec", 2, "delete", nil),
	})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 3 || results[0].Op != "delete" {
		t.Fatalf("section hard delete = %+v", results)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='course_sections' AND id='tail-mut-sec'", syncV2OwnerA); n != 0 {
		t.Fatalf("hard-deleted section row still present")
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	items = syncV2ChangesFor(resp, "course_sections", "tail-mut-sec")
	if len(items) != 3 || items[2].Op != "delete" || items[2].Version != 3 || (len(items[2].Body) != 0 && string(items[2].Body) != "null") {
		t.Fatalf("section tombstone changes = %+v", items)
	}

	// 归属只认会话：伪造顶层 owner 字段仍写入会话 owner 名下。
	forged := tailCourse("tail-forged-course", "伪造归属")
	mut := syncV2MutationMap("tail-cm5", "courses", "tail-forged-course", 0, "upsert", forged)
	mut["owner"] = syncV2OwnerB
	results = syncV2PostMutations(t, mux, parent, []any{mut})
	if len(results) != 1 || results[0].Status != "ok" {
		t.Fatalf("forged-owner course mutation = %+v", results)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='courses' AND id='tail-forged-course'", syncV2OwnerA); n != 1 {
		t.Fatalf("course mutation not stored under session owner")
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='courses' AND id='tail-forged-course'", syncV2OwnerB); n != 0 {
		t.Fatalf("course mutation forged into other owner")
	}
}

func tailSeedSyncLogs(t *testing.T, s *store, now time.Time) (oldSeq2, minRetainedSeq int64) {
	t.Helper()
	old := now.AddDate(0, 0, -120).UTC().Format(time.RFC3339Nano)
	recent := now.AddDate(0, 0, -10).UTC().Format(time.RFC3339Nano)
	rows := []struct{ id, at string }{
		{"ret-old-1", old}, {"ret-old-2", old}, {"ret-new-1", recent}, {"ret-new-2", recent},
	}
	for _, r := range rows {
		res, err := s.Exec(`INSERT INTO sync_changes(owner,kind,id,learner_id,version,op,body,created_at)
			VALUES(?,?,?,?,1,'upsert','{}',?)`, syncV2OwnerA, "cards", r.id, "", r.at)
		if err != nil {
			t.Fatalf("insert sync_change %s: %v", r.id, err)
		}
		seq, _ := res.LastInsertId()
		if r.id == "ret-old-2" {
			oldSeq2 = seq
		}
		if r.id == "ret-new-1" {
			minRetainedSeq = seq
		}
	}
	for _, r := range []struct{ id, at string }{{"ret-m-old", old}, {"ret-m-new", recent}} {
		if _, err := s.Exec(`INSERT INTO sync_receipts(owner,mutation_id,digest,result,created_at) VALUES(?,?,?, '{}', ?)`,
			syncV2OwnerA, r.id, "digest-"+r.id, r.at); err != nil {
			t.Fatalf("insert receipt %s: %v", r.id, err)
		}
	}
	// record_versions 与业务行必须在清理后原样保留（哪怕其变更已过期）。
	for _, id := range []string{"ret-old-1", "ret-new-1"} {
		if _, err := s.Exec(`INSERT INTO record_versions(owner,kind,id,version,deleted) VALUES(?, 'cards', ?, 4, 0)`,
			syncV2OwnerA, id); err != nil {
			t.Fatalf("insert record_version %s: %v", id, err)
		}
	}
	for _, id := range []string{"ret-old-1", "ret-new-1"} {
		if _, err := s.Exec(`INSERT INTO user_records(owner,kind,id,body) VALUES(?, 'cards', ?, '{}')`,
			syncV2OwnerA, id); err != nil {
			t.Fatalf("insert business row %s: %v", id, err)
		}
	}
	return oldSeq2, minRetainedSeq
}

func TestSyncRetentionCleanupOnStartupAnd410Bound(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	path := filepath.Join(dir, "wordy.db")
	t.Setenv("WORDY_SYNC_RETENTION_DAYS", "90")
	s, err := openStore(path)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	syncV2Seed(t, s)
	oldSeq2, minRetainedSeq := tailSeedSyncLogs(t, s, now)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	mux := syncV2Mux(s)

	// 物理清理前，界外 since 已按保留下界返回 410（行尚在库内亦然）。
	_ = oldSeq2
	if rec := syncV2Do(t, mux, parent, "GET", fmt.Sprintf("/api/sync/v2/changes?since=%d", minRetainedSeq-2), nil); rec.Code != 410 {
		t.Fatalf("pre-cleanup below-bound since -> %d %s, want 410", rec.Code, rec.Body.String())
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// 重启触发启动清理：过期 sync_changes/sync_receipts 删除，保留期内与
	// record_versions、业务行不受影响。
	s2, err := openStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if got := r13Count(t, s2.DB, "SELECT COUNT(*) FROM sync_changes WHERE owner=?", syncV2OwnerA); got != 2 {
		t.Fatalf("sync_changes after cleanup = %d, want 2", got)
	}
	if got := r13Count(t, s2.DB, "SELECT COUNT(*) FROM sync_receipts WHERE owner=?", syncV2OwnerA); got != 1 {
		t.Fatalf("sync_receipts after cleanup = %d, want 1", got)
	}
	if got := r13Count(t, s2.DB, "SELECT COUNT(*) FROM record_versions WHERE owner=?", syncV2OwnerA); got != 2 {
		t.Fatalf("record_versions after cleanup = %d, want 2", got)
	}
	if got := r13Count(t, s2.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='cards'", syncV2OwnerA); got != 2 {
		t.Fatalf("business rows after cleanup = %d, want 2", got)
	}

	mux2 := syncV2Mux(s2)
	// since=0：返回保留区间内全部变更。
	resp := syncV2GetChanges(t, mux2, parent, "since=0")
	if len(resp.Items) != 2 {
		t.Fatalf("since=0 items after cleanup = %+v", resp.Items)
	}
	// 界外游标（数值与 cursor 两种形态）：410 RESET_REQUIRED。
	seq1 := fmt.Sprintf("since=%d", minRetainedSeq-2) // 1：错过已清理的 seq=2
	if rec := syncV2Do(t, mux2, parent, "GET", "/api/sync/v2/changes?"+seq1, nil); rec.Code != 410 || rec.Body.String() != "RESET_REQUIRED\n" {
		t.Fatalf("below-bound numeric since -> %d %q", rec.Code, rec.Body.String())
	}
	belowCursor := encodeSyncCursor(syncCursorPayload{Owner: syncV2OwnerA, Mode: sessionModeParent, Learner: syncV2LearnerA, Seq: minRetainedSeq - 2})
	if rec := syncV2Do(t, mux2, parent, "GET", "/api/sync/v2/changes?since="+belowCursor, nil); rec.Code != 410 {
		t.Fatalf("below-bound cursor since -> %d %s", rec.Code, rec.Body.String())
	}
	// 下界恰好（since = minRetained-1）：不丢变更，200 返回保留区间。
	resp = syncV2GetChanges(t, mux2, parent, fmt.Sprintf("since=%d", minRetainedSeq-1))
	if len(resp.Items) != 2 {
		t.Fatalf("at-bound items = %+v", resp.Items)
	}
}

func TestSyncRetentionCleanupFunctionBatchesAndDisabled(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -200).UTC().Format(time.RFC3339Nano)
	recent := now.AddDate(0, 0, -1).UTC().Format(time.RFC3339Nano)
	for i := 0; i < 5; i++ {
		if _, err := s.Exec(`INSERT INTO sync_changes(owner,kind,id,learner_id,version,op,body,created_at)
			VALUES(?, 'cards', ?, '', 1, 'upsert', '{}', ?)`, syncV2OwnerA, fmt.Sprintf("batch-old-%d", i), old); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Exec(`INSERT INTO sync_changes(owner,kind,id,learner_id,version,op,body,created_at)
			VALUES(?, 'cards', ?, '', 1, 'upsert', '{}', ?)`, syncV2OwnerA, fmt.Sprintf("batch-new-%d", i), recent); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := s.Exec(`INSERT INTO sync_receipts(owner,mutation_id,digest,result,created_at) VALUES(?, ?, 'd', '{}', ?)`,
			syncV2OwnerA, fmt.Sprintf("batch-m-old-%d", i), old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Exec(`INSERT INTO sync_receipts(owner,mutation_id,digest,result,created_at) VALUES(?, 'batch-m-new', 'd', '{}', ?)`,
		syncV2OwnerA, recent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec(`INSERT INTO record_versions(owner,kind,id,version,deleted) VALUES(?, 'cards', 'batch-old-0', 9, 0)`, syncV2OwnerA); err != nil {
		t.Fatal(err)
	}

	// retention=0 禁用：不删任何行（直接函数口径）。
	delCh, delRc, err := cleanupExpiredSyncLogs(context.Background(), s.DB, 0, now, 2)
	if err != nil || delCh != 0 || delRc != 0 {
		t.Fatalf("cleanup disabled = %d/%d err=%v", delCh, delRc, err)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM sync_changes WHERE owner=?", syncV2OwnerA); got != 7 {
		t.Fatalf("disabled cleanup changed sync_changes = %d", got)
	}

	// 小批循环（batch=2）：多批删尽过期行，保留期内与 record_versions 不动。
	delCh, delRc, err = cleanupExpiredSyncLogs(context.Background(), s.DB, 90, now, 2)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if delCh != 5 || delRc != 3 {
		t.Fatalf("cleanup deleted changes/receipts = %d/%d, want 5/3", delCh, delRc)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM sync_changes WHERE owner=? AND created_at=?", syncV2OwnerA, recent); got != 2 {
		t.Fatalf("retained sync_changes = %d, want 2", got)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM record_versions WHERE owner=? AND kind='cards' AND id='batch-old-0' AND version=9", syncV2OwnerA); got != 1 {
		t.Fatalf("record_versions touched by cleanup")
	}
}

func TestSyncRetentionDisabledZeroKeepsOldRowsOnReopen(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	path := filepath.Join(dir, "wordy.db")
	t.Setenv("WORDY_SYNC_RETENTION_DAYS", "0")
	s, err := openStore(path)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	syncV2Seed(t, s)
	_, minRetainedSeq := tailSeedSyncLogs(t, s, now)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := openStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if got := r13Count(t, s2.DB, "SELECT COUNT(*) FROM sync_changes WHERE owner=?", syncV2OwnerA); got != 4 {
		t.Fatalf("sync_changes with retention=0 = %d, want 4", got)
	}
	if got := r13Count(t, s2.DB, "SELECT COUNT(*) FROM sync_receipts WHERE owner=?", syncV2OwnerA); got != 2 {
		t.Fatalf("sync_receipts with retention=0 = %d, want 2", got)
	}
	// retention=0 时界外判定禁用：旧游标仍可拉取其后全部变更（200）。
	mux := syncV2Mux(s2)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	resp := syncV2GetChanges(t, mux, parent, fmt.Sprintf("since=%d", minRetainedSeq-2))
	if len(resp.Items) != 3 { // seq=2 之后共 3 条（ret-old-2 之后：新1、新2 及 seq=2 本身之后的全部）
		// since=1 返回 seq 2,3,4 共 3 条。
		t.Fatalf("retention=0 since items = %+v", resp.Items)
	}
}

func TestSyncRetentionDaysFromEnv(t *testing.T) {
	cases := []struct {
		name string
		set  bool
		val  string
		want int
	}{
		{"unset-empty", false, "", 90},
		{"default-90", true, contracted90(), 90},
		{"zero-disabled", true, "0", 0},
		{"custom", true, "30", 30},
		{"invalid-fallback", true, "abc", 90},
		{"negative-fallback", true, "-5", 90},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv("WORDY_SYNC_RETENTION_DAYS", tc.val)
			} else {
				os.Unsetenv("WORDY_SYNC_RETENTION_DAYS")
			}
			if got := syncRetentionDaysFromEnv(); got != tc.want {
				t.Fatalf("syncRetentionDaysFromEnv() = %d, want %d", got, tc.want)
			}
		})
	}
}

func contracted90() string { return "90" }
