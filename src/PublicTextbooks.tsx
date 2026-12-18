import { useEffect, useRef, useState } from "react";
import { Check, ChevronDown, ChevronUp } from "lucide-react";
import { mergeAbortSignals } from "./abortSignal";
import { api, post } from "./db";
import { retryAfterStaleScope } from "./staleScopeRetry";
import { CardLibrary } from "./CardLibrary";
import { player } from "./player";
import { publishedCollection } from "./publicCollections";
import type { Card, Collection, Course, CourseSection, Speed } from "./types";
import "./public-textbooks.css";

type PublicUnit = Collection & { cardCount: number };
type PublicVolume = CourseSection & {
  collections: PublicUnit[];
  unitCount: number;
  cardCount: number;
  added: boolean;
  newUnitCount?: number;
};
type PublicTextbook = Course & { sections: PublicVolume[] };
type AddVolumeResponse = {
  alreadyAdded: boolean;
  copiedUnits: number;
  copiedCards: number;
};

function UnitPreview({ unitId, speed, onError }: { unitId: string; speed: Speed; onError: (message: string) => void }) {
  const [preview, setPreview] = useState<{ collection: Collection; cards: Card[] }>();
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 12000);
    void publishedCollection(unitId, merged.signal)
      .then(result => { if (!controller.signal.aborted) setPreview(result); })
      .catch(error => { if (!controller.signal.aborted) setError((error as Error).message); })
      .finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); player.stop(); };
  }, [unitId, revision]);

  if (error) return <div className="notice" role="alert">
    {error} <button type="button" onClick={() => { setError(""); setRevision(value => value + 1); }}>重试</button>
  </div>;
  if (!preview) return <p className="panel" role="status">正在加载单元卡片…</p>;
  return <CardLibrary readOnly selected={unitId} cards={preview.cards} collections={[preview.collection]}
    speed={speed} onError={onError} onSaved={async () => {}} />;
}

export function PublicTextbooks({ speed, onAdded, onOpenFamilyCatalog, onError }: {
  speed: Speed;
  onAdded?: () => Promise<void>;
  onOpenFamilyCatalog?: () => void;
  onError: (message: string) => void;
}) {
  const [courses, setCourses] = useState<PublicTextbook[]>();
  const [loadingError, setLoadingError] = useState("");
  const [revision, setRevision] = useState(0);
  const [selectedCourseId, setSelectedCourseId] = useState("");
  const [expandedVolumes, setExpandedVolumes] = useState<Record<string, boolean>>({});
  const [previewUnit, setPreviewUnit] = useState("");
  const [addingId, setAddingId] = useState("");
  const [feedback, setFeedback] = useState<{ id: string; text: string; error?: boolean }>();
  const pendingAdd = useRef(false);

  useEffect(() => {
    const controller = new AbortController();
    // 冷启动直达公共资料库时 App 挂载后的 loadLearners 会再次切换学习档案作用域，
    // 在途的目录请求被 db 作用域信号中止并以 StaleScopeError 拒绝（可能未发出请求）。
    // 组件仍挂载时以新作用域自动重拉有限次（见 staleScopeRetry），耗尽才落可见错误态。
    void retryAfterStaleScope(async () => {
      const merged = mergeAbortSignals([controller.signal], 12000);
      try {
        return await api<{ courses: PublicTextbook[] }>("/public/catalog", {
          signal: merged.signal,
        });
      } finally {
        merged.cleanup();
      }
    }, () => controller.signal.aborted)
      .then(result => {
        if (!controller.signal.aborted) setCourses(result.courses);
      })
      .catch(error => {
        if (!controller.signal.aborted) setLoadingError((error as Error).message);
      });
    return () => { controller.abort(); };
  }, [revision]);

  const addVolume = async (volume: PublicVolume) => {
    if (pendingAdd.current || (volume.added && !volume.newUnitCount)) return;
    pendingAdd.current = true;
    setAddingId(volume.id);
    setFeedback(undefined);
    try {
      // The API deduplicates whole-volume imports and incrementally syncs newly published units.
      const result = await post<AddVolumeResponse>("/public/sections/" + encodeURIComponent(volume.id) + "/add", {});
      setCourses(current => current?.map(course => ({
        ...course,
        sections: course.sections.map(section => section.id === volume.id
          ? { ...section, added: true, newUnitCount: 0 }
          : section),
      })));
      setFeedback({
        id: volume.id,
        text: result.alreadyAdded
          ? (result.copiedUnits > 0
            ? `已同步「${volume.name}」的 ${result.copiedUnits} 个新单元、${result.copiedCards} 张卡片。`
            : "此册已在家庭教材目录中，暂无新增单元。")
          : `已添加「${volume.name}」，共 ${result.copiedUnits} 个单元、${result.copiedCards} 张卡片。`,
      });
      await onAdded?.();
    } catch (error) {
      setFeedback({ id: volume.id, text: (error as Error).message, error: true });
    } finally {
      pendingAdd.current = false;
      setAddingId("");
    }
  };

  const visibleCourse = courses?.find(course => course.id === selectedCourseId) ?? courses?.[0];

  // 展示组织与家庭教材页一致：教材页签 → 教材头卡 → 册行（展开看单元网格 → 点单元预览）。
  return <div className="catalog-page textbook-panel" aria-label="公共教材目录">
    {loadingError ? <div className="notice" role="alert">
      {loadingError} <button type="button" onClick={() => { setLoadingError(""); setRevision(value => value + 1); }}>重试</button>
    </div> : !courses ? <p role="status">正在读取公共教材…</p>
      : !courses.length && <p className="muted">暂无已发布的公共教材。</p>}
    {courses && courses.length > 0 && (
      <div className="catalog-course-tabs" role="group" aria-label="选择公共教材">
        {courses.map(course => (
          <button
            type="button"
            key={course.id}
            className={visibleCourse?.id === course.id ? "primary" : ""}
            aria-pressed={visibleCourse?.id === course.id}
            onClick={() => { player.stop(); setSelectedCourseId(course.id); }}
          >
            {course.name}
          </button>
        ))}
      </div>
    )}
    {visibleCourse && (
      <section className="panel course-card">
        <div className="section-head">
          <div>
            <h3 className="catalog-course-title">{visibleCourse.name}</h3>
            <small className="muted" style={{ display: "block", marginTop: 6 }}>
              {[[visibleCourse.publisher, visibleCourse.stage].filter(Boolean).join(" · "), `共 ${visibleCourse.sections.length} 个册次`]
                .filter(Boolean)
                .join(" · ") || "公共教材"}
            </small>
            {visibleCourse.description && <p className="muted" style={{ margin: "6px 0 0" }}>{visibleCourse.description}</p>}
          </div>
        </div>
        <div className="section-list">
          {visibleCourse.sections.length === 0 && <p className="muted">该教材下还没有册次。</p>}
          {visibleCourse.sections.map(volume => {
            const expanded = !!expandedVolumes[volume.id];
            return (
              <div className={`course-section-box${expanded ? " is-expanded" : ""}`} key={volume.id}>
                <div className="section-head catalog-section-head">
                  <button
                    type="button"
                    className="catalog-collapse-btn"
                    aria-expanded={expanded}
                    aria-label={`${expanded ? "收起" : "展开"} ${volume.name}`}
                    title={expanded ? "收起单元" : "展开单元"}
                    onClick={() =>
                      setExpandedVolumes((prev) => ({ ...prev, [volume.id]: !expanded }))
                    }
                  >
                    {expanded ? (
                      <ChevronUp size={16} aria-hidden="true" />
                    ) : (
                      <ChevronDown size={16} aria-hidden="true" />
                    )}
                  </button>
                  <div className="catalog-section-title">
                    <div className="catalog-section-title-row">
                      <h4>
                        {volume.name}
                        {volume.code && <span className="badge">{volume.code}</span>}
                      </h4>
                      <span className="muted catalog-section-count">
                        {volume.unitCount} 个单元 · {volume.cardCount} 张卡片
                      </span>
                    </div>
                  </div>
                  <div className="actions catalog-section-actions">
                    {volume.added && (volume.newUnitCount ? (
                      <span className="badge status-badge">有 {volume.newUnitCount} 个新单元</span>
                    ) : (
                      <span className="badge status-badge is-completed"><Check size={14} aria-hidden="true" /> 已添加</span>
                    ))}
                    {volume.added ? <>
                      {(volume.newUnitCount ?? 0) > 0 && (
                        <button type="button" className="primary" disabled={!!addingId} onClick={() => void addVolume(volume)}>
                          {addingId === volume.id ? "正在同步…" : `同步新单元（+${volume.newUnitCount}）`}
                        </button>
                      )}
                      {onOpenFamilyCatalog && <button type="button" onClick={onOpenFamilyCatalog}>打开家庭教材目录</button>}
                    </> : (
                      <button type="button" className="primary" disabled={!!addingId} onClick={() => void addVolume(volume)}>
                        {addingId === volume.id ? "正在添加…" : "添加整册到家庭"}
                      </button>
                    )}
                  </div>
                </div>
                {feedback?.id === volume.id && (
                  <p className="notice textbook-feedback" role={feedback.error ? "alert" : "status"}>{feedback.text}</p>
                )}
                {expanded && (
                  <div className="textbook-volume-body">
                    {volume.description && <p className="muted textbook-volume-desc">{volume.description}</p>}
                    {volume.collections.length === 0 ? (
                      <p className="muted catalog-section-empty">该册暂无单元。</p>
                    ) : (
                      <div className="catalog-unit-grid">
                        {volume.collections.map(unit => (
                          <article className="unit-tile catalog-unit-card" key={unit.id}>
                            <div className="catalog-unit-top">
                              <div className="unit-tile-head">
                                <div className="catalog-unit-meta">
                                  {unit.unitCode && (
                                    <span className="badge catalog-unit-code">{unit.unitCode}</span>
                                  )}
                                </div>
                                <span className="muted catalog-unit-count">{unit.cardCount} 张卡</span>
                              </div>
                              <strong className="catalog-unit-title" title={unit.name}>{unit.name}</strong>
                            </div>
                            <div className="catalog-unit-actions">
                              <button
                                type="button"
                                className={previewUnit === unit.id ? "primary" : ""}
                                aria-pressed={previewUnit === unit.id}
                                aria-label={`${previewUnit === unit.id ? "收起" : "预览"}单元 ${unit.name}`}
                                onClick={() => setPreviewUnit(current => current === unit.id ? "" : unit.id)}
                              >
                                {previewUnit === unit.id ? "收起预览" : "预览单元"}
                              </button>
                            </div>
                          </article>
                        ))}
                      </div>
                    )}
                    {previewUnit && volume.collections.some(unit => unit.id === previewUnit) && (
                      <UnitPreview key={previewUnit} unitId={previewUnit} speed={speed} onError={onError} />
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </section>
    )}
  </div>;
}
