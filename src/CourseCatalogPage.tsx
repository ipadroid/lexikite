import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, ChevronUp, FileText, FolderOpen, MoreHorizontal, Plus, RefreshCw, Send, SlidersHorizontal } from "lucide-react";
import { api, captureScope, isCurrentScope, post } from "./db";
import {
  buildCourseCatalogFromLocal,
  readLocalCatalogRows,
  shouldFallBackToLocalCatalog,
  shouldUseLocalCatalog,
  type CourseCatalogCourseNode,
  type CourseCatalogResponse,
  type CourseCatalogSectionNode,
  type LocalCatalogRows,
} from "./courseCatalogLocal";
import { ModalDialog } from "./ModalDialog";
import { VolumeUnitsModal } from "./VolumeUnitsModal";
import "./public-textbooks.css";
import type {
  Collection,
  Course,
  CourseCoverageNode,
  CourseCoverageReport,
  CourseSection,
  SectionCoverageNode,
  SessionMode,
  UnitCoverageNode,
} from "./types";

// 目录树类型定义已移至 courseCatalogLocal.ts（本地组装纯函数与服务端响应同构），
// 此处再导出保既有引用方（AssignmentsPage/AdminPublicTextbooks）不变。
export type {
  CourseCatalogCourseNode,
  CourseCatalogResponse,
  CourseCatalogSectionNode,
} from "./courseCatalogLocal";

export function CourseCatalogPage({
  learnerId,
  learnerName,
  sessionMode,
  allCollections,
  onOpenUnit,
  onOpenCards,
  onAssignUnit,
  onCatalogChanged,
  onError,
  compact = false,
  refreshKey = 0,
}: {
  learnerId: string;
  learnerName: string;
  sessionMode: SessionMode;
  allCollections: Collection[];
  onOpenUnit: (collectionId: string) => void;
  /** 单元卡「卡片」入口（家长）：跳卡片库并选中该卡片库；未传不显示。 */
  onOpenCards?: (collectionId: string) => void;
  /** 单元卡「布置」入口（家长）：跳任务页打开布置弹窗并预填该卡片库；未传不显示。 */
  onAssignUnit?: (collectionId: string) => void;
  onCatalogChanged: () => Promise<void>;
  onError: (message: string) => void;
  compact?: boolean;
  refreshKey?: number;
}) {
  const isParent = sessionMode === "parent" && !compact;
  const [catalog, setCatalog] = useState<CourseCatalogResponse>();
  const [coverage, setCoverage] = useState<CourseCoverageReport>();
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [selectedCourseKey, setSelectedCourseKey] = useState("");
  const [expandedSections, setExpandedSections] = useState<Record<string, boolean>>({});

  // 教材创建/编辑表单
  const [showCourseForm, setShowCourseForm] = useState(false);
  const [editingCourseId, setEditingCourseId] = useState("");
  const [courseName, setCourseName] = useState("");
  const [coursePublisher, setCoursePublisher] = useState("");
  const [courseStage, setCourseStage] = useState("");
  const [courseOrder, setCourseOrder] = useState(0);

  // 册次创建/编辑表单
  const [sectionCourseId, setSectionCourseId] = useState("");
  const [editingSectionId, setEditingSectionId] = useState("");
  const [sectionName, setSectionName] = useState("");
  const [sectionCode, setSectionCode] = useState("");
  const [sectionOrder, setSectionOrder] = useState(0);

  // 册次 ··· 菜单展开态（同时只开一个）
  const [sectionMenuId, setSectionMenuId] = useState("");
  // 教材头 ··· 菜单（编辑/删除教材收口于此，主操作区只留同步与添加册次）
  const [courseMenuOpen, setCourseMenuOpen] = useState(false);

  // 管理单元弹窗
  const [manageSectionId, setManageSectionId] = useState("");
  const [syncNotice, setSyncNotice] = useState("");

  // 目录唯一加载入口（小尾巴三）：
  // - 被动打开（挂载）：本地优先——IDB 三仓有完整教材结构时本地组装展示（离线可开）；
  //   结构不完整/本地为空/本地读取失败时回退服务器 /course-catalog；
  //   服务器也失败但本地有部分行时展示本地未归类（结构不完整不白屏）。
  // - preferServer（写后刷新、显式刷新按钮）：强制回源读一次，不用可能陈旧的本地。
  // coverage 始终走服务器，失败降级 undefined（既有口径不变）。
  // 全程捕获 scope：切换学习档案/模式后迟到的结果不写回（与 StudentCatalog 同口径）。
  const loadCatalog = useCallback(async (options?: { preferServer?: boolean }) => {
    const preferServer = options?.preferServer ?? false;
    const scope = captureScope();
    setLoading(true);
    try {
      const coverageUrl = learnerId
        ? "/reports/course-coverage?learnerId=" + encodeURIComponent(learnerId)
        : "/reports/course-coverage";
      const coveragePromise = api<CourseCoverageReport>(coverageUrl, {}, scope).catch(() => undefined);

      let localRows: LocalCatalogRows | undefined;
      if (!preferServer) {
        try {
          localRows = await readLocalCatalogRows(scope);
        } catch {
          if (!isCurrentScope(scope)) return;
          localRows = undefined;
        }
        if (!isCurrentScope(scope)) return;
      }

      let cat: CourseCatalogResponse;
      if (localRows && shouldUseLocalCatalog(localRows, preferServer)) {
        cat = buildCourseCatalogFromLocal(localRows);
      } else {
        try {
          cat = await api<CourseCatalogResponse>("/course-catalog", {}, scope);
        } catch (err) {
          if (!isCurrentScope(scope)) return;
          if (localRows && shouldFallBackToLocalCatalog(localRows, preferServer)) {
            cat = buildCourseCatalogFromLocal(localRows);
          } else {
            throw err;
          }
        }
      }
      if (!isCurrentScope(scope)) return;
      const cov = await coveragePromise;
      if (!isCurrentScope(scope)) return;
      setCatalog(cat);
      setCoverage(cov);
    } catch (err) {
      if (!isCurrentScope(scope)) return;
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      if (isCurrentScope(scope)) setLoading(false);
    }
  }, [learnerId, onError]);

  // 写后统一收口：写请求刚在服务器成功，先强制回源读目录保证即时反映，
  // 再走既有 onCatalogChanged（App 侧 synchronize(true)）把变更同步落盘；
  // 此后的被动打开从本地读到的即是合成后的树。
  // 不选「先 synchronize 再读本地」：App 的 synchronize 吞掉失败只返回
  // 布尔且本组件 props 拿不到该信号，同步失败时读本地会静默陈旧；
  // 回源读不依赖同步成败，写后立即可见。
  const refreshAfterWrite = useCallback(async () => {
    await loadCatalog({ preferServer: true });
    await onCatalogChanged();
  }, [loadCatalog, onCatalogChanged]);

  useEffect(() => {
    void loadCatalog();
  }, [loadCatalog]);

  // App 紧凑视图的「刷新目录」按钮只递增 refreshKey：视为显式刷新回源，
  // 挂载时的初值不触发（由上一个 effect 本地优先加载）。
  const lastRefreshKey = useRef(refreshKey);
  useEffect(() => {
    if (lastRefreshKey.current === refreshKey) return;
    lastRefreshKey.current = refreshKey;
    void loadCatalog({ preferServer: true });
  }, [loadCatalog, refreshKey]);

  const coverageIndex = useMemo(() => {
    const courses = new Map<string, CourseCoverageNode>();
    const sections = new Map<string, SectionCoverageNode>();
    const units = new Map<string, UnitCoverageNode>();
    for (const c of coverage?.courses ?? []) {
      courses.set(c.courseId, c);
      for (const s of c.sections) {
        sections.set(s.sectionId, s);
        for (const u of s.units) units.set(u.collectionId, u);
      }
    }
    for (const u of coverage?.unassigned ?? []) units.set(u.collectionId, u);
    return { courses, sections, units };
  }, [coverage]);

  const activeCollections = useMemo(
    () => allCollections.filter((c) => !c.deleted && !c.archived),
    [allCollections],
  );

  const saveCourse = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!courseName.trim() || busy) return;
    setBusy(true);
    try {
      await post<Course>("/courses", {
        id: editingCourseId || crypto.randomUUID(),
        name: courseName.trim(),
        publisher: coursePublisher.trim(),
        stage: courseStage.trim(),
        sortOrder: Math.max(0, Number(courseOrder) || 0),
      });
      setShowCourseForm(false);
      setEditingCourseId("");
      setCourseName("");
      setCoursePublisher("");
      setCourseStage("");
      setCourseOrder(0);
      await refreshAfterWrite();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const deleteCourse = async (course: Course) => {
    if (busy || !window.confirm(`确定删除教材“${course.name}”吗？其下卡片库将变为未归类，不会删除卡片。`)) return;
    setBusy(true);
    try {
      await api("/courses/" + encodeURIComponent(course.id), { method: "DELETE" });
      await refreshAfterWrite();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const saveSection = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!sectionCourseId || !sectionName.trim() || busy) return;
    setBusy(true);
    try {
      await post<CourseSection>("/course-sections", {
        id: editingSectionId || crypto.randomUUID(),
        courseId: sectionCourseId,
        name: sectionName.trim(),
        code: sectionCode.trim(),
        sortOrder: Math.max(0, Number(sectionOrder) || 0),
      });
      setSectionCourseId("");
      setEditingSectionId("");
      setSectionName("");
      setSectionCode("");
      setSectionOrder(0);
      await refreshAfterWrite();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const deleteSection = async (section: CourseSection) => {
    if (busy || !window.confirm(`确定删除册次“${section.name}”吗？已归入的卡片库将变为未归类。`)) return;
    setBusy(true);
    try {
      await api("/course-sections/" + encodeURIComponent(section.id), { method: "DELETE" });
      await refreshAfterWrite();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const submitManagedUnits = async (sectionId: string, units: Collection[]) => {
    if (busy) return;
    setBusy(true);
    try {
      await post("/course-sections/" + encodeURIComponent(sectionId) + "/collections", {
        replace: true,
        items: units.map((unit, sortOrder) => ({
          collectionId: unit.id,
          unitCode: (unit.unitCode ?? "").trim(),
          sortOrder,
        })),
      });
      setManageSectionId("");
      await refreshAfterWrite();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const syncCourseUnits = async (course: CourseCatalogCourseNode) => {
    const linkedSections = course.sections.filter((s) => Boolean(s.sourceId));
    if (busy || linkedSections.length === 0) return;
    setBusy(true);
    setSyncNotice("");
    try {
      let copiedUnits = 0;
      let copiedCards = 0;
      for (const sec of linkedSections) {
        const res = await post<{ copiedUnits: number; copiedCards: number }>(
          "/public/sections/" + encodeURIComponent(sec.sourceId!) + "/add",
          {},
        );
        copiedUnits += res.copiedUnits ?? 0;
        copiedCards += res.copiedCards ?? 0;
      }
      await refreshAfterWrite();
      setSyncNotice(
        copiedUnits > 0
          ? `已从公共教材同步 ${copiedUnits} 个新单元（${copiedCards} 张卡片）。`
          : "当前教材已是最新，暂无新增公共单元。",
      );
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  if (loading && !catalog) {
    return (
      <div className="panel" role="status">
        正在加载教材目录与学习覆盖率…
      </div>
    );
  }

  const coursesList = catalog?.courses ?? [];
  const visibleCourse =
    coursesList.find((c) => c.id === selectedCourseKey) ?? coursesList[0];
  const sectionCourse = coursesList.find((c) => c.id === sectionCourseId);
  const manageSection = coursesList
    .flatMap((c) => c.sections)
    .find((s) => s.id === manageSectionId);

  // 单元网格卡（册内与未归类共用）：去学习为既有动线，卡片/布置为家长快捷入口（回调由 App 提供）。
  const renderCatalogUnitCard = (unit: Collection) => {
    const unitCov = coverageIndex.units.get(unit.id);
    const cardTotal = unitCov?.totalCards ?? unit.cardCount;
    return (
      <article className="unit-tile catalog-unit-card" key={unit.id}>
        <div className="catalog-unit-top">
          <div className="unit-tile-head">
            <div className="catalog-unit-meta">
              {unit.unitCode && (
                <span className="badge catalog-unit-code">{unit.unitCode}</span>
              )}
            </div>
            {typeof cardTotal === "number" && (
              <span className="muted catalog-unit-count">{cardTotal} 张卡</span>
            )}
          </div>
          <strong className="catalog-unit-title" title={unit.name}>{unit.name}</strong>
        </div>
        {unitCov && (
          <div className="catalog-unit-progress">
            <div className="coverage-track" aria-hidden="true">
              <div
                className="coverage-fill is-practiced"
                style={{ width: `${Math.min(100, Math.max(0, unitCov.coveragePercent))}%` }}
              />
              <div
                className="coverage-fill is-mastered"
                style={{ width: `${Math.min(100, Math.max(0, unitCov.masteryPercent))}%` }}
              />
            </div>
            <div className="catalog-unit-progress-labels">
              <span>已练 {unitCov.practicedCards}/{unitCov.totalCards}</span>
              <span className="is-mastered">已巩固 {unitCov.masteredCards}</span>
            </div>
          </div>
        )}
        <div className="catalog-unit-actions">
          <button
            type="button"
            className="primary"
            onClick={() => onOpenUnit(unit.id)}
          >
            去学习
          </button>
          {isParent && onOpenCards && (
            <button type="button" onClick={() => onOpenCards(unit.id)}>
              <FileText size={14} aria-hidden="true" /> 卡片
            </button>
          )}
          {isParent && onAssignUnit && (
            <button type="button" onClick={() => onAssignUnit(unit.id)}>
              <Send size={14} aria-hidden="true" /> 布置
            </button>
          )}
        </div>
      </article>
    );
  };

  return (
    <div className="catalog-page">
      {/* 页头标题面板已移除：页面直接从教材页签开始；强制刷新目录改为页签行右侧图标钮。 */}
      {coursesList.length > 0 && (
        <div className="catalog-course-tabs" role="group" aria-label="选择教材">
          {coursesList.map((item) => (
            <button
              type="button"
              key={item.id}
              className={visibleCourse?.id === item.id ? "primary" : ""}
              aria-pressed={visibleCourse?.id === item.id}
              onClick={() => setSelectedCourseKey(item.id)}
            >
              {item.name}
            </button>
          ))}
          <button
            type="button"
            className="catalog-refresh-btn"
            title="刷新目录"
            aria-label="刷新目录"
            disabled={busy}
            onClick={() => void loadCatalog({ preferServer: true })}
          >
            <RefreshCw size={15} aria-hidden="true" />
          </button>
          {isParent && (
            <button
              type="button"
              className="primary catalog-add-course-btn"
              disabled={busy}
              onClick={() => {
                setEditingCourseId("");
                setCourseName("");
                setCoursePublisher("");
                setCourseStage("");
                setCourseOrder(catalog?.courses.length ?? 0);
                setShowCourseForm(true);
              }}
            >
              <Plus size={15} aria-hidden="true" /> 添加教材
            </button>
          )}
        </div>
      )}

      {catalog?.courses.length === 0 && (
        <div className="panel">
          <p className="muted">
            {isParent
              ? "还没有创建教材。可以点击上方“添加教材”，或到“公共卡片库”一键添加整册公共教材。"
              : "还没有教材目录，可以直接从下方未归类卡片库开始学习。"}
          </p>
        </div>
      )}

      {syncNotice && (
        <div className="notice" role="status">
          {syncNotice}
          <button type="button" onClick={() => setSyncNotice("")}>
            关闭
          </button>
        </div>
      )}

      {visibleCourse && (() => {
        const course = visibleCourse;
        const courseCov = coverageIndex.courses.get(course.id);
        const hasLinkedSections = course.sections.some((s) => Boolean(s.sourceId));
        return (
          <section className="panel course-card" key={course.id}>
            <div className="section-head">
              <div>
                <h3 className="catalog-course-title">{course.name}</h3>
                <small className="muted" style={{ display: "block", marginTop: 6 }}>
                  {[course.publisher, course.stage].filter(Boolean).join(" · ") || "家庭教材"}
                  {` · 共 ${course.sections.length} 个册次`}
                  {courseCov?.completed && " · 整套已覆盖完成"}
                </small>
              </div>
              {isParent && (
                <div className="actions catalog-course-actions">
                  {hasLinkedSections && (
                    <button
                      type="button"
                      className="catalog-sync-btn"
                      disabled={busy}
                      onClick={() => void syncCourseUnits(course)}
                    >
                      <RefreshCw size={14} aria-hidden="true" /> 同步公共更新
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      setSectionCourseId(course.id);
                      setEditingSectionId("");
                      setSectionName("");
                      setSectionCode("");
                      setSectionOrder(course.sections.length);
                    }}
                  >
                    <Plus size={14} aria-hidden="true" /> 添加册次
                  </button>
                  <div className="catalog-menu-wrap">
                    <button
                      type="button"
                      className="catalog-menu-trigger"
                      aria-haspopup="menu"
                      aria-expanded={courseMenuOpen}
                      aria-label="教材更多操作"
                      disabled={busy}
                      onClick={() => setCourseMenuOpen((prev) => !prev)}
                    >
                      <MoreHorizontal size={18} aria-hidden="true" />
                    </button>
                    {courseMenuOpen && (
                      <>
                        <button
                          type="button"
                          className="catalog-menu-backdrop"
                          aria-label="关闭菜单"
                          onClick={() => setCourseMenuOpen(false)}
                        />
                        <div className="catalog-menu" role="menu" aria-label="教材操作">
                          <button
                            type="button"
                            role="menuitem"
                            disabled={busy}
                            onClick={() => {
                              setCourseMenuOpen(false);
                              setEditingCourseId(course.id);
                              setCourseName(course.name);
                              setCoursePublisher(course.publisher || "");
                              setCourseStage(course.stage || "");
                              setCourseOrder(course.sortOrder ?? 0);
                              setShowCourseForm(true);
                            }}
                          >
                            编辑教材
                          </button>
                          <button
                            type="button"
                            role="menuitem"
                            className="catalog-menu-danger"
                            disabled={busy}
                            onClick={() => {
                              setCourseMenuOpen(false);
                              void deleteCourse(course);
                            }}
                          >
                            删除教材
                          </button>
                        </div>
                      </>
                    )}
                  </div>
                </div>
              )}
            </div>
            {/* 整册覆盖条按参考组织形式不再单独成行展示：进度在各册/单元行内呈现。 */}

            <div className="section-list">
              {course.sections.length === 0 && (
                <p className="muted">该教材下还没有册次。</p>
              )}
              {course.sections.map((section) => {
                const secCov = coverageIndex.sections.get(section.id);
                const isCollapsed = !expandedSections[section.id];
                return (
                  <div className={`course-section-box${isCollapsed ? "" : " is-expanded"}`} key={section.id}>
                    <div className="section-head catalog-section-head">
                      <button
                        type="button"
                        className="catalog-collapse-btn"
                        aria-expanded={!isCollapsed}
                        aria-label={`${isCollapsed ? "展开" : "收起"} ${section.name}`}
                        title={isCollapsed ? "展开单元" : "收起单元"}
                        onClick={() =>
                          setExpandedSections((prev) => ({
                            ...prev,
                            [section.id]: isCollapsed,
                          }))
                        }
                      >
                        {isCollapsed ? (
                          <ChevronDown size={16} aria-hidden="true" />
                        ) : (
                          <ChevronUp size={16} aria-hidden="true" />
                        )}
                      </button>
                      <div className="catalog-section-title">
                        <div className="catalog-section-title-row">
                          <h4>
                            {section.name}
                            {section.code && <span className="badge">{section.code}</span>}
                          </h4>
                          <span className="muted catalog-section-count">{section.collections.length} 个单元</span>
                        </div>
                        {secCov && (
                          <div className="catalog-section-progress">
                            <div className="coverage-track" aria-hidden="true">
                              <div
                                className="coverage-fill is-practiced"
                                style={{ width: `${Math.min(100, Math.max(0, secCov.coveragePercent))}%` }}
                              />
                              <div
                                className="coverage-fill is-mastered"
                                style={{ width: `${Math.min(100, Math.max(0, secCov.masteryPercent))}%` }}
                              />
                            </div>
                            <small className="muted">
                              已练 {secCov.coveragePercent.toFixed(0)}% · 已巩固 {secCov.masteryPercent.toFixed(0)}%
                            </small>
                          </div>
                        )}
                      </div>
                      {isParent && (
                        <div className="actions catalog-section-actions">
                          <button
                            type="button"
                            className="catalog-manage-btn"
                            disabled={busy}
                            onClick={() => setManageSectionId(section.id)}
                          >
                            <SlidersHorizontal size={15} aria-hidden="true" /> 管理单元
                          </button>
                          <div className="catalog-menu-wrap">
                            <button
                              type="button"
                              className="catalog-menu-trigger"
                              aria-haspopup="menu"
                              aria-expanded={sectionMenuId === section.id}
                              aria-label={`${section.name} 更多操作`}
                              disabled={busy}
                              onClick={() => setSectionMenuId((prev) => (prev === section.id ? "" : section.id))}
                            >
                              <MoreHorizontal size={18} aria-hidden="true" />
                            </button>
                            {sectionMenuId === section.id && (
                              <>
                                <button
                                  type="button"
                                  className="catalog-menu-backdrop"
                                  aria-label="关闭菜单"
                                  onClick={() => setSectionMenuId("")}
                                />
                                <div className="catalog-menu" role="menu" aria-label={`${section.name} 操作`}>
                                  <button
                                    type="button"
                                    role="menuitem"
                                    disabled={busy}
                                    onClick={() => {
                                      setSectionMenuId("");
                                      setSectionCourseId(course.id);
                                      setEditingSectionId(section.id);
                                      setSectionName(section.name);
                                      setSectionCode(section.code || "");
                                      setSectionOrder(section.sortOrder ?? 0);
                                    }}
                                  >
                                    编辑册次信息
                                  </button>
                                  <button
                                    type="button"
                                    role="menuitem"
                                    className="catalog-menu-danger"
                                    disabled={busy}
                                    onClick={() => {
                                      setSectionMenuId("");
                                      void deleteSection(section);
                                    }}
                                  >
                                    删除册次
                                  </button>
                                </div>
                              </>
                            )}
                          </div>
                        </div>
                      )}
                    </div>

                    {!isCollapsed && (
                      section.collections.length === 0 ? (
                        <p className="muted catalog-section-empty">该册次下暂无单元卡片库。</p>
                      ) : (
                        <div className="catalog-unit-grid">
                          {section.collections.map(renderCatalogUnitCard)}
                        </div>
                      )
                    )}
                  </div>
                );
              })}
            </div>
          </section>
        );
      })()}

      {catalog && catalog.unassignedCollections.length > 0 && (
        <section className="panel">
          <h3>
            <FolderOpen size={18} aria-hidden="true" /> 未归类卡片库
          </h3>
          <p className="muted">尚未归入任何教材册次的卡片库，仍可直接点击学习。</p>
          <div className="catalog-unit-grid">
            {catalog.unassignedCollections.map(renderCatalogUnitCard)}
          </div>
        </section>
      )}
      <ModalDialog
        open={isParent && showCourseForm}
        title={editingCourseId ? "编辑教材" : "新建教材"}
        busy={busy}
        onClose={() => setShowCourseForm(false)}
      >
        <form className="card-form" onSubmit={saveCourse}>
          <div className="form-grid">
            <label>
              教材名称 *
              <input
                required
                maxLength={80}
                placeholder="如：人教版 PEP 英语"
                value={courseName}
                onChange={(e) => setCourseName(e.target.value)}
              />
            </label>
            <label>
              出版社
              <input
                maxLength={80}
                placeholder="可选"
                value={coursePublisher}
                onChange={(e) => setCoursePublisher(e.target.value)}
              />
            </label>
            <label>
              学段
              <input
                maxLength={80}
                placeholder="如：小学 / 初中"
                value={courseStage}
                onChange={(e) => setCourseStage(e.target.value)}
              />
            </label>
            <label>
              排序
              <input
                type="number"
                min={0}
                value={courseOrder}
                onChange={(e) => setCourseOrder(Number(e.target.value))}
              />
            </label>
          </div>
          <div className="actions">
            <button type="submit" className="primary" disabled={busy || !courseName.trim()}>
              保存教材
            </button>
            <button type="button" disabled={busy} onClick={() => setShowCourseForm(false)}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>
      <ModalDialog
        open={isParent && Boolean(sectionCourseId)}
        title={
          editingSectionId
            ? "编辑册次"
            : `为「${sectionCourse?.name || ""}」添加册次`
        }
        busy={busy}
        onClose={() => setSectionCourseId("")}
      >
        <form className="card-form" onSubmit={saveSection}>
          <div className="form-grid">
            <label>
              册次名称 *
              <input
                required
                maxLength={80}
                placeholder="如：三年级上册"
                value={sectionName}
                onChange={(e) => setSectionName(e.target.value)}
              />
            </label>
            <label>
              册次编号
              <input
                maxLength={40}
                placeholder="如：3A"
                value={sectionCode}
                onChange={(e) => setSectionCode(e.target.value)}
              />
            </label>
            <label>
              排序
              <input
                type="number"
                min={0}
                value={sectionOrder}
                onChange={(e) => setSectionOrder(Number(e.target.value))}
              />
            </label>
          </div>
          <div className="actions">
            <button type="submit" className="primary" disabled={busy || !sectionName.trim()}>
              保存册次
            </button>
            <button type="button" disabled={busy} onClick={() => setSectionCourseId("")}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>
      <VolumeUnitsModal
        open={isParent && Boolean(manageSectionId)}
        sectionName={manageSection?.name ?? ""}
        initialUnits={manageSection?.collections ?? []}
        // 一站式抽屉：可添加范围含未归类与已归在他册的卡片库（保存走 replace 全量提交，
        // 与原「归入卡片库」非 replace 挂接口径一致地改写 courseSectionId，跨册移动不丢）。
        choices={manageSection
          ? activeCollections.filter((item) => !manageSection.collections.some((unit) => unit.id === item.id))
          : []}
        drawer
        busy={busy}
        onClose={() => setManageSectionId("")}
        onSave={(units) => {
          if (manageSection) void submitManagedUnits(manageSection.id, units);
        }}
      />
    </div>
  );
}
