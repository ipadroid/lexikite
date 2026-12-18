import { useCallback, useEffect, useMemo, useState } from "react";
import { ChevronDown, ChevronUp, Search } from "lucide-react";
import { api, captureScope, isCurrentScope } from "./db";
import {
  buildCourseCatalogFromLocal,
  readLocalCatalogRows,
  shouldFallBackToLocalCatalog,
  shouldUseLocalCatalog,
  type LocalCatalogRows,
} from "./courseCatalogLocal";
import {
  buildStudentCatalogView,
  defaultExpandedSectionId,
  type StudentCatalogCoverageLike,
  type StudentCatalogResponseLike,
  type StudentUnitProgress,
} from "./studentCatalogModel";
import "./student-catalog.css";

/**
 * 学生只读教材（R09）：册次展开、单元搜索、学习/练习入口，进度取当前档案的
 * 覆盖率报告（URL 固定带 learnerId）。本组件只发 GET
 * （/course-catalog、/reports/course-coverage），不渲染编辑/归档/复制/
 * 删除/归类等任何管理动作，也不会调用任何写接口。
 * 视图结构与搜索全部来自 studentCatalogModel 纯函数。
 *
 * 目录数据源（小尾巴三）：与家长端同源同构，改本地优先——IDB 三仓有完整
 * 教材结构时用与家长端同一组装纯函数（courseCatalogLocal）本地组装，
 * 结构不完整/本地为空/本地读取失败回退服务器 /course-catalog，服务器
 * 失败但本地有部分行时展示本地未归类；coverage 仍走服务器并降级。
 * 学生视图模型对归档单元的过滤在 studentCatalogModel 内保持不变。
 */
export function StudentCatalog({
  learnerId,
  onOpenUnit,
  onOpenPracticeUnit,
  onError,
  refreshKey = 0,
}: {
  learnerId: string;
  onOpenUnit: (collectionId: string) => void;
  onOpenPracticeUnit: (collectionId: string) => void;
  onError: (message: string) => void;
  refreshKey?: number;
}) {
  const [catalog, setCatalog] = useState<StudentCatalogResponseLike>();
  const [coverage, setCoverage] = useState<StudentCatalogCoverageLike>();
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [query, setQuery] = useState("");
  const [expandOverrides, setExpandOverrides] = useState<Record<string, boolean>>({});

  const load = useCallback(async () => {
    const scope = captureScope();
    setLoading(true);
    setFailed(false);
    try {
      const coverageUrl = learnerId
        ? "/reports/course-coverage?learnerId=" + encodeURIComponent(learnerId)
        : "/reports/course-coverage";
      const coveragePromise = api<StudentCatalogCoverageLike>(coverageUrl, {}, scope).catch(() => undefined);

      let localRows: LocalCatalogRows | undefined;
      try {
        localRows = await readLocalCatalogRows(scope);
      } catch {
        if (!isCurrentScope(scope)) return;
        localRows = undefined;
      }
      if (!isCurrentScope(scope)) return;

      let cat: StudentCatalogResponseLike;
      if (localRows && shouldUseLocalCatalog(localRows)) {
        cat = buildCourseCatalogFromLocal(localRows);
      } else {
        try {
          cat = await api<StudentCatalogResponseLike>("/course-catalog", {}, scope);
        } catch (err) {
          if (!isCurrentScope(scope)) return;
          if (localRows && shouldFallBackToLocalCatalog(localRows)) {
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
      setFailed(true);
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      if (isCurrentScope(scope)) setLoading(false);
    }
  }, [learnerId, onError]);

  useEffect(() => {
    void load();
  }, [load, refreshKey]);

  const view = useMemo(
    () => (catalog ? buildStudentCatalogView(catalog, query, coverage) : undefined),
    [catalog, query, coverage],
  );
  const defaultExpandedId = useMemo(
    () => (view ? defaultExpandedSectionId(view) : undefined),
    [view],
  );
  const searching = query.trim().length > 0;
  const isExpanded = (sectionId: string) =>
    searching || (expandOverrides[sectionId] ?? sectionId === defaultExpandedId);
  const toggleSection = (sectionId: string, currentlyExpanded: boolean) => {
    setExpandOverrides((prev) => ({ ...prev, [sectionId]: !currentlyExpanded }));
  };

  if (loading && !catalog) {
    return (
      <div className="panel" role="status" aria-busy="true">
        正在打开你的教材…
      </div>
    );
  }
  if (failed && !catalog) {
    return (
      <div className="panel student-catalog-empty" role="alert">
        <p>教材还没有打开成功，本地已学内容不受影响。</p>
        <button type="button" onClick={() => void load()}>
          重新打开教材
        </button>
      </div>
    );
  }
  if (!view) return null;

  const hasAnyUnit =
    view.courses.some((c) => c.sections.some((s) => s.units.length > 0)) ||
    view.unassigned.length > 0;

  return (
    <div className="student-catalog">
      <div className="student-catalog-search">
        <Search size={20} aria-hidden="true" />
        <label className="sr-only" htmlFor="student-catalog-search-input">
          搜索单元
        </label>
        <input
          id="student-catalog-search-input"
          type="search"
          value={query}
          placeholder="搜索单元名称，如 Unit 3"
          onChange={(event) => setQuery(event.target.value)}
        />
      </div>

      {!hasAnyUnit && (
        <div className="panel student-catalog-empty" role="status">
          {searching ? (
            <p>没有找到包含「{query.trim()}」的单元，换个关键词试试。</p>
          ) : (
            <p>还没有教材，请家长添加教材后再来学习。</p>
          )}
        </div>
      )}

      {view.courses.map((course) => (
        <section className="panel student-catalog-course" key={course.id} aria-label={course.name}>
          <div className="student-catalog-course-head">
            <h3>{course.name}</h3>
            {course.subtitle && <small className="muted">{course.subtitle}</small>}
          </div>
          {course.progress && <ProgressLine progress={course.progress} />}
          {course.sections.map((section) => {
            const expanded = isExpanded(section.id);
            return (
              <div className="student-catalog-section" key={section.id}>
                <div className="student-catalog-section-head">
                  <h4>
                    {section.name}
                    {section.code && <span className="badge">{section.code}</span>}
                  </h4>
                  {section.progress && <ProgressLine progress={section.progress} compact />}
                  <button
                    type="button"
                    className="student-catalog-section-toggle"
                    aria-expanded={expanded}
                    aria-label={`${expanded ? "收起" : "展开"} ${section.name}`}
                    onClick={() => toggleSection(section.id, expanded)}
                  >
                    {expanded ? (
                      <ChevronUp size={20} aria-hidden="true" />
                    ) : (
                      <ChevronDown size={20} aria-hidden="true" />
                    )}
                  </button>
                </div>
                {expanded &&
                  (section.units.length === 0 ? (
                    <p className="muted student-catalog-empty">这一册还没有单元。</p>
                  ) : (
                    <div className="student-catalog-units">
                      {section.units.map((unit) => (
                        <UnitRow
                          key={unit.id}
                          name={unit.name}
                          unitCode={unit.unitCode}
                          progress={unit.progress}
                          onLearn={() => onOpenUnit(unit.id)}
                          onPractice={() => onOpenPracticeUnit(unit.id)}
                        />
                      ))}
                    </div>
                  ))}
              </div>
            );
          })}
        </section>
      ))}

      {view.unassigned.length > 0 && (
        <section className="panel student-catalog-course" aria-label="未归类卡片库">
          <div className="student-catalog-course-head">
            <h3>其他卡片库</h3>
          </div>
          <div className="student-catalog-units">
            {view.unassigned.map((unit) => (
              <UnitRow
                key={unit.id}
                name={unit.name}
                unitCode={unit.unitCode}
                progress={unit.progress}
                onLearn={() => onOpenUnit(unit.id)}
                onPractice={() => onOpenPracticeUnit(unit.id)}
              />
            ))}
          </div>
        </section>
      )}
    </div>
  );
}

function ProgressLine({ progress, compact = false }: { progress: StudentUnitProgress; compact?: boolean }) {
  const percent = Math.min(100, Math.max(0, progress.coveragePercent));
  return (
    <div className="student-catalog-progress">
      {!compact && (
        <div className="student-catalog-progress-labels">
          <span>
            练过 <b>{progress.practicedCards}/{progress.totalCards}</b>
          </span>
          <span>掌握 {progress.masteredCards}/{progress.totalCards}</span>
          {progress.completed && <span>整套已完成</span>}
        </div>
      )}
      <div className="student-catalog-progress-track" aria-hidden="true">
        <div className="student-catalog-progress-fill" style={{ width: `${percent}%` }} />
      </div>
      <span className="sr-only">
        练过 {progress.practicedCards} 个，共 {progress.totalCards} 个
      </span>
    </div>
  );
}

function UnitRow({
  name,
  unitCode,
  progress,
  onLearn,
  onPractice,
}: {
  name: string;
  unitCode?: string;
  progress?: StudentUnitProgress;
  onLearn: () => void;
  onPractice: () => void;
}) {
  return (
    <article className="student-catalog-unit">
      <div className="student-catalog-unit-main">
        {unitCode && <span className="student-catalog-unit-code">{unitCode}</span>}
        <strong className="student-catalog-unit-name">{name}</strong>
        {progress && (
          <span className="student-catalog-unit-meta">
            <span>
              练过 {progress.practicedCards}/{progress.totalCards}
            </span>
            <span>掌握 {progress.masteredCards}/{progress.totalCards}</span>
            {progress.completed && <span>已完成</span>}
          </span>
        )}
      </div>
      <div className="student-catalog-unit-actions">
        <button type="button" className="primary" onClick={onLearn} aria-label={`学习 ${name}`}>
          学习
        </button>
        <button type="button" onClick={onPractice} aria-label={`练习 ${name}`}>
          练习
        </button>
      </div>
    </article>
  );
}
