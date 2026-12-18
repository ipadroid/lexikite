import { useEffect, useRef, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { api, post } from "./db";
import { prepareKeySound, type KeySound } from "./keySounds";
import { PaperBuilder } from "./PaperBuilder";
import type { PracticeResult, PracticeRun, RunSummary } from "./paperPracticeTypes";
import { player } from "./player";
import { playRecording } from "./playRecording";
import { createSubmitRequestTracker, practiceRetryFingerprint } from "./submitRequestId";
import { PracticeQuestion } from "./PracticeQuestion";
import { practiceModeNames, resultLabels, type QuestionAnswer } from "./practiceQuestionModel";
import { TypingWord } from "./TypingPractice";
import type { Card, Speed } from "./types";
import "./paper-practice.css";

export function PaperPractice({ cards, collectionId, collectionName, speed, sound, onSaved, onError, onSessionActiveChange }: {
  cards: Card[]; collectionId: string; collectionName: string; speed: Speed; sound: KeySound;
  onSaved: () => Promise<void>; onError: (message: string) => void;
  // 组卷练习进行中回调（提升到 App 供专注模式隐藏学生导航；小结后回调 false）。
  onSessionActiveChange?: (active: boolean) => void;
}) {
  const [session, setSession] = useState<{ run: PracticeRun; autoplay?: Promise<boolean> }>();
  const [busy, setBusy] = useState(false);
  const active = useRef(false);
  const activeRun = useRef<PracticeRun>();
  // 重练意图 requestId：同一原 run 失败重试（包括返回列表后重新进入）复用同一 ID，
  // 换原 run 指纹变化自动换新，成功后重置（策略见 submitRequestId）。
  const retryTrackerRef = useRef<ReturnType<typeof createSubmitRequestTracker>>(undefined);
  retryTrackerRef.current ??= createSubmitRequestTracker();
  useEffect(() => {
    active.current = true;
    return () => { active.current = false; player.stop(); };
  }, []);

  const sessionActive = Boolean(session?.run.question);
  const onSessionActiveChangeRef = useRef(onSessionActiveChange);
  onSessionActiveChangeRef.current = onSessionActiveChange;
  useEffect(() => {
    onSessionActiveChangeRef.current?.(sessionActive);
  }, [sessionActive]);
  useEffect(
    () => () => {
      onSessionActiveChangeRef.current?.(false);
    },
    [],
  );

  const open = (run: PracticeRun) => {
    if (!active.current) return;
    player.stop();
    const question = run.question;
    const autoplay = question?.audioText && (question.mode === "typing" || question.mode === "dictation")
      ? playRecording(question.audioText, speed, "practice")
      : undefined;
    setSession({ run, autoplay });
    activeRun.current = run;
  };
  const resume = async (id: string) => {
    setBusy(true);
    try { open(await api<PracticeRun>("/practice-runs/" + encodeURIComponent(id))); }
    catch (err) { onError(err instanceof Error ? err.message : String(err)); }
    finally { setBusy(false); }
  };
  const retry = async (id: string) => {
    setBusy(true);
    const requestId = retryTrackerRef.current?.idFor(practiceRetryFingerprint(id)) ?? crypto.randomUUID();
    try {
      open(await post<PracticeRun>("/practice-runs/" + encodeURIComponent(id) + "/retry", { requestId }));
      retryTrackerRef.current?.reset();
    } catch (err) { onError(err instanceof Error ? err.message : String(err)); }
    finally { setBusy(false); }
  };
  const back = () => {
    player.stop();
    setSession(undefined);
    activeRun.current = undefined;
    // 不重置重练意图跟踪器：返回后重新打开同一 run 点重练仍是同一次意图，
    // 须复用同一 requestId 命中后端回放，避免响应丢失后重复建重练卷；
    // 换原 run 时指纹变化会自动换新 ID。
  };

  if (session) {
    const { run, autoplay } = session;
    return <>
      <div className="paper-session-heading">
        <div><h2>{run.title}</h2><small className="muted">{run.collectionName}{run.retryOf && " · 错题重练"}</small></div>
        <button type="button" onClick={back}>返回任务列表</button>
      </div>
      {run.question ? <PaperRunQuestion key={run.id + ":" + run.answered} {...{ run, speed, sound, autoplay, onError, onSaved }} onNext={next => {
        if (activeRun.current === run) open(next);
      }} />
        : <PaperSummary run={run} busy={busy} onRetry={() => void retry(run.id)} />}
    </>;
  }
  return <>
    <PaperBuilder {...{ cards, collectionId, collectionName }} onStart={open} />
    <PaperHistory busy={busy} onOpen={resume} />
  </>;
}

function PaperRunQuestion({ run, speed, sound, autoplay, onError, onSaved, onNext }: {
  run: PracticeRun; speed: Speed; sound: KeySound; autoplay?: Promise<boolean>;
  onError: (message: string) => void; onSaved: () => Promise<void>; onNext: (run: PracticeRun) => void;
}) {
  const question = run.question!;
  const next = useRef<PracticeRun>();
  const typingLock = useRef(false);
  const started = useRef(Date.now());
  const [busy, setBusy] = useState(false);
  const submit = async (answer: QuestionAnswer) => {
    const result = await post<PracticeResult>("/practice-runs/" + encodeURIComponent(run.id) + "/answers",
      { ...answer, position: run.answered });
    if (question.mode !== "typing") void onSaved().catch(err => onError(String(err)));
    return result;
  };
  if (question.mode === "typing") {
    return <TypingWord card={{ word: question.heading, ipa: question.ipa ?? "", meaning: question.detail ?? "" }}
      submitLabel={run.answered + 1 === run.total ? "查看结果" : "下一题 →"}
      index={run.answered} total={run.total} {...{ speed, sound, busy }} onNext={async answer => {
        if (typingLock.current) return;
        typingLock.current = true;
        player.stop();
        setBusy(true);
        try {
          const result = await submit({ answer, hint: false, revealed: false, replays: 0, durationMs: Date.now() - started.current });
          onNext(result.run);
        } catch (err) {
          typingLock.current = false;
          onError(err instanceof Error ? err.message : String(err));
        } finally { setBusy(false); }
      }} />;
  }
  return <PracticeQuestion {...{ question, speed, sound, autoplay, onError }} number={run.answered + 1} total={run.total}
    finishLabel="查看结果" onNext={() => { if (next.current) onNext(next.current); }} onSubmit={async answer => {
      const result = await submit(answer);
      if (result.feedback.result === "completed") throw new Error("答题反馈无效，请返回任务列表后继续");
      next.current = result.run;
      return { ...result.feedback, result: result.feedback.result };
    }} />;
}

function PaperSummary({ run, busy, onRetry }: { run: PracticeRun; busy: boolean; onRetry: () => void }) {
  const scores = run.scores ?? [];
  const correct = scores.filter(score => score.mode !== "typing").reduce((sum, score) => sum + score.correct, 0);
  const formal = scores.filter(score => score.mode !== "typing").reduce((sum, score) => sum + score.total, 0);
  const typing = scores.find(score => score.mode === "typing");
  return <section className="panel paper-summary" aria-label="组卷结果">
    <h2>组卷练习完成</h2>
    <p>{formal > 0 && `独立答对 ${correct} / ${formal} 题。`}
      {typing && `打字拼写完成 ${typing.correct} / ${typing.total} 题。`}</p>
    <ul className="paper-scores">{scores.map(score => <li key={score.mode}>
      <span>{practiceModeNames[score.mode]}</span><strong>{score.correct} / {score.total}</strong>
    </li>)}</ul>
    {run.retry > 0 && <button type="button" className="primary" disabled={busy} onClick={onRetry}>重练错题（{run.retry} 题）</button>}
    <details className="paper-review">
      <summary>查看逐题记录</summary>
      <ol>{run.review?.map(item => <li key={item.position}>
        <strong>{item.feedback.english}</strong><span className="badge">{practiceModeNames[item.mode]}</span>
        <small>{item.feedback.result === "completed" ? "跟打完成" : resultLabels[item.feedback.result]}</small>
        <p>你的答案：{item.answer || "（未填写）"} · 参考答案：{item.feedback.reference}</p>
      </li>)}</ol>
    </details>
  </section>;
}

function PaperHistory({ busy, onOpen }: { busy: boolean; onOpen: (id: string) => Promise<void> }) {
  const [offset, setOffset] = useState(0);
  const [page, setPage] = useState<{ items: RunSummary[]; more: boolean }>();
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setPage(undefined);
    setError("");
    const merged = mergeAbortSignals([controller.signal], 10000);
    void api<{ items: RunSummary[]; more: boolean }>("/practice-runs?offset=" + offset, {
      signal: merged.signal,
    }).then(next => { if (!controller.signal.aborted) setPage(next); })
      .catch(err => { if (!controller.signal.aborted) setError(err instanceof Error ? err.message : String(err)); })
      .finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); };
  }, [offset, refresh]);
  return <section className="panel paper-history" aria-label="我的练习任务">
    <div className="section-head"><h2>我的练习任务</h2><button type="button" onClick={() => setRefresh(value => value + 1)}>刷新任务</button></div>
    {error ? <p className="notice" role="alert">{error}</p> : !page
      ? <p role="status">正在读取练习任务…</p> : page.items.length === 0
        ? <p className="muted">还没有练习任务。组卷后会保存题目和已提交的答题进度。</p> : null}
    <ul>{page?.items.map(item => <li key={item.id}>
      <div><strong>{item.title}</strong><small>{item.collectionName} · {item.answered} / {item.total} 题{item.retryOf && " · 错题重练"}</small></div>
      <button type="button" disabled={busy} aria-label={(item.answered === item.total ? "查看结果：" : "继续作答：") + item.title}
        onClick={() => void onOpen(item.id)}>{item.answered === item.total ? "查看结果" : "继续作答"}</button>
    </li>)}</ul>
    {(offset > 0 || page?.more) && <div className="actions">
      <button type="button" disabled={offset === 0} onClick={() => setOffset(offset - 20)}>上一页</button>
      <span>第 {offset / 20 + 1} 页</span>
      <button type="button" disabled={!page?.more} onClick={() => setOffset(offset + 20)}>下一页</button>
    </div>}
  </section>;
}
