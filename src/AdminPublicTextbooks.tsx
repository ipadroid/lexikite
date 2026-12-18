import { useEffect, useState, type FormEvent } from "react";
import { ChevronDown, ChevronUp } from "lucide-react";
import { api, post } from "./db";
import { ModalDialog } from "./ModalDialog";
import { VolumeUnitsModal } from "./VolumeUnitsModal";
import type { CourseCatalogResponse } from "./CourseCatalogPage";
import type { Collection, Course, CourseSection } from "./types";
import "./public-textbooks.css";

const adminPublic = "/admin/public";
const loadCatalog = (signal?: AbortSignal) =>
  api<CourseCatalogResponse>(adminPublic + "/course-catalog", { signal });

function nextOrder(items: { sortOrder?: number }[]) {
  return Math.max(0, ...items.map(item => item.sortOrder ?? 0)) + 1;
}

function TextbookFields({ item }: { item: Course | CourseSection }) {
  return <div className="form-grid textbook-fields">
    <label>{"courseId" in item ? "册次名称" : "教材名称"}<input name="name" required maxLength={80} defaultValue={item.name} /></label>
    {"courseId" in item
      ? <label>册次编号<input name="code" maxLength={40} defaultValue={item.code} /></label>
      : <>
        <label>出版社<input name="publisher" maxLength={80} defaultValue={item.publisher} /></label>
        <label>学段<input name="stage" maxLength={80} defaultValue={item.stage} /></label>
      </>}
    <label>排序（从小到大）<input name="sortOrder" type="number" min={0} required defaultValue={item.sortOrder ?? 0} /></label>
    <label className="textbook-description">简介<textarea name="description" maxLength={500} rows={2} defaultValue={item.description} /></label>
  </div>;
}

function readTextbookFields(data: FormData) {
  return {
    name: String(data.get("name") ?? "").trim(),
    description: String(data.get("description") ?? "").trim(),
    sortOrder: Number(data.get("sortOrder")),
  };
}

export function AdminPublicTextbooks() {
  const [catalog, setCatalog] = useState<CourseCatalogResponse>();
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [courseForm, setCourseForm] = useState<Course>();
  const [sectionForm, setSectionForm] = useState<CourseSection>();
  const [unitSection, setUnitSection] = useState("");
  const [revision, setRevision] = useState(0);
  const [selectedCourseId, setSelectedCourseId] = useState("");
  const [expandedVolumes, setExpandedVolumes] = useState<Record<string, boolean>>({});

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void loadCatalog(controller.signal).then(setCatalog).catch(error => {
      if (!controller.signal.aborted) setError((error as Error).message);
    }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [revision]);

  const save = async (path: string, data: unknown, message: string, close?: () => void) => {
    if (busy) return;
    setBusy(true);
    setNotice("");
    setError("");
    try {
      await post(adminPublic + path, data);
      close?.();
      setNotice(message);
      setCatalog(await loadCatalog());
    } catch (error) {
      setError((error as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const saveCourse = (event: FormEvent<HTMLFormElement>, course: Course) => {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    void save("/courses", {
      ...course,
      ...readTextbookFields(data),
      publisher: String(data.get("publisher") ?? "").trim(),
      stage: String(data.get("stage") ?? "").trim(),
    }, "已保存教材", () => setCourseForm(undefined));
  };

  const saveSection = (event: FormEvent<HTMLFormElement>, section: CourseSection) => {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    void save("/course-sections", {
      ...section,
      ...readTextbookFields(data),
      code: String(data.get("code") ?? "").trim(),
    }, section.published === false ? "已保存册次草稿" : "已保存册次", () => setSectionForm(undefined));
  };

  const chooseCourse = (course: Course) => {
    setSectionForm(undefined);
    setUnitSection("");
    setCourseForm(course);
  };
  const chooseSection = (section: CourseSection) => {
    setCourseForm(undefined);
    setUnitSection("");
    setSectionForm(section);
  };
  const courses = catalog?.courses ?? [];
  const choices = catalog?.unassignedCollections.filter(item => !item.archived) ?? [];
  const activeUnitSection = courses.flatMap(course => course.sections).find(section => section.id === unitSection);

  const publishUnits = async (targets: Collection[], message: string) => {
    if (busy || targets.length === 0) return;
    setBusy(true);
    setNotice("");
    setError("");
    try {
      for (const unit of targets) {
        await post(adminPublic + "/collections", { ...unit, published: true });
      }
      setNotice(message);
      setCatalog(await loadCatalog());
    } catch (err) {
      setError((err as Error).message);
      throw err;
    } finally {
      setBusy(false);
    }
  };

  const visibleCourse = courses.find(course => course.id === selectedCourseId) ?? courses[0];

  // 展示组织与用户端公共教材一致：教材页签 → 教材头卡 → 册行（展开看单元网格，管理操作保留在册头）。
  return <div className="catalog-page textbook-panel" aria-label="公共教材管理" aria-busy={loading || busy}>
    {loading && <p role="status">正在读取公共教材…</p>}
    {error && <div className="notice" role="alert">
      {error} <button type="button" disabled={busy || loading} onClick={() => setRevision(value => value + 1)}>刷新目录</button>
    </div>}
    {notice && <p className="notice" role="status">{notice}</p>}
    {catalog && !courses.length && <p className="muted">暂无公共教材。</p>}
    {courses.length > 0 && (
      <div className="catalog-course-tabs" role="group" aria-label="选择公共教材">
        {courses.map(course => (
          <button
            type="button"
            key={course.id}
            className={visibleCourse?.id === course.id ? "primary" : ""}
            aria-pressed={visibleCourse?.id === course.id}
            onClick={() => setSelectedCourseId(course.id)}
          >
            {course.name}{course.archived ? "（已归档）" : ""}
          </button>
        ))}
        <button type="button" className="primary admin-textbook-new-course" disabled={loading || busy || !catalog} onClick={() =>
          chooseCourse({ id: crypto.randomUUID(), name: "", sortOrder: nextOrder(courses) })}>新建教材</button>
      </div>
    )}
    {visibleCourse && (() => {
      const { sections, ...course } = visibleCourse;
      return (
        <section className="panel course-card">
          <div className="section-head">
            <div>
              <h3 className="catalog-course-title">{course.name}{course.archived && <span className="badge">已归档</span>}</h3>
              <small className="muted" style={{ display: "block", marginTop: 6 }}>
                {[[course.publisher, course.stage].filter(Boolean).join(" · "), `共 ${sections.length} 个册次`]
                  .filter(Boolean)
                  .join(" · ") || "公共教材"}
              </small>
              {course.description && <p className="muted" style={{ margin: "6px 0 0" }}>{course.description}</p>}
            </div>
            <div className="textbook-actions">
              <button type="button" disabled={busy} onClick={() => chooseCourse(course)}>编辑教材</button>
              <button type="button" disabled={busy || course.archived} onClick={() => chooseSection({
                id: crypto.randomUUID(), courseId: course.id, name: "", sortOrder: nextOrder(sections), published: false,
              })}>新建册次</button>
            </div>
          </div>
          <div className="section-list">
            {sections.length === 0 && <p className="muted">该教材下还没有册次。</p>}
            {sections.map(section => {
              const { collections, ...record } = section;
              const draftUnits = collections.filter(unit => !unit.published && !unit.archived);
              const publishedUnits = collections.filter(unit => unit.published && !unit.archived).length;
              const released = section.published ?? publishedUnits > 0;
              const expanded = !!expandedVolumes[section.id];
              const archived = !!section.archived || !!course.archived;
              return (
                <div className={`course-section-box${expanded ? " is-expanded" : ""}`} key={section.id}>
                  <div className="section-head catalog-section-head">
                    <button
                      type="button"
                      className="catalog-collapse-btn"
                      aria-expanded={expanded}
                      aria-label={`${expanded ? "收起" : "展开"} ${section.name}`}
                      title={expanded ? "收起单元" : "展开单元"}
                      onClick={() =>
                        setExpandedVolumes((prev) => ({ ...prev, [section.id]: !expanded }))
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
                          {section.name}
                          {section.code && <span className="badge">{section.code}</span>}
                        </h4>
                        <span className="muted catalog-section-count">
                          {collections.length} 个单元 · {publishedUnits} 个已发布卡片库
                        </span>
                      </div>
                    </div>
                    <div className="actions catalog-section-actions">
                      <span className={`badge status-badge${released && !archived ? " is-completed" : ""}`}>
                        {archived ? "已归档" : released ? "已发布" : "草稿"}
                      </span>
                      <button type="button" disabled={busy} onClick={() => chooseSection(record)}>编辑册次</button>
                      <button type="button" disabled={busy} onClick={() => {
                        setCourseForm(undefined);
                        setSectionForm(undefined);
                        setUnitSection(section.id);
                      }}>管理单元</button>
                      {draftUnits.length > 0 && !section.archived && !course.archived && (
                        <button type="button" disabled={busy} onClick={() =>
                          void publishUnits(draftUnits, `已发布 ${draftUnits.length} 个草稿单元`)}>
                          发布全部草稿单元
                        </button>
                      )}
                      <button type="button" className={released ? undefined : "primary"}
                        disabled={busy || (!released && (!publishedUnits || !!section.archived || !!course.archived))}
                        onClick={() => void save("/course-sections", { ...record, published: !released }, released ? "已撤回册次" : "已发布册次")}>
                        {released ? "撤回发布" : "发布册次"}
                      </button>
                    </div>
                  </div>
                  {draftUnits.length > 0 && (
                    <p className="muted admin-section-hint">其中 {draftUnits.length} 个草稿单元家长暂不可见，需发布卡片库后才会在公共资料库显示。</p>
                  )}
                  {!publishedUnits && <p className="muted admin-section-hint">{released ? "暂无家庭可见的单元。" : "发布前请加入已发布的公共卡片库。"}</p>}
                  {expanded && (
                    <div className="textbook-volume-body">
                      {section.description && <p className="muted textbook-volume-desc">{section.description}</p>}
                      {collections.length === 0 ? (
                        <p className="muted catalog-section-empty">该册暂无单元。</p>
                      ) : (
                        <div className="catalog-unit-grid">
                          {collections.map(unit => (
                            <article className="unit-tile catalog-unit-card" key={unit.id}>
                              <div className="catalog-unit-top">
                                <div className="unit-tile-head">
                                  <div className="catalog-unit-meta">
                                    {unit.unitCode && (
                                      <span className="badge catalog-unit-code">{unit.unitCode}</span>
                                    )}
                                  </div>
                                  <span className={`badge status-badge${unit.published && !unit.archived ? " is-completed" : ""}`}>
                                    {unit.archived ? "已归档" : unit.published ? "已发布" : "草稿"}
                                  </span>
                                </div>
                                <strong className="catalog-unit-title" title={unit.name}>{unit.name}</strong>
                              </div>
                              {!unit.published && !unit.archived && (
                                <div className="catalog-unit-actions">
                                  <button type="button" disabled={busy} onClick={() =>
                                    void publishUnits([unit], `已发布卡片库「${unit.name}」`)}>
                                    发布卡片库
                                  </button>
                                </div>
                              )}
                            </article>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </section>
      );
    })()}
    <ModalDialog
      open={Boolean(courseForm)}
      title={courseForm?.name ? "编辑教材" : "新建教材"}
      busy={busy}
      onClose={() => setCourseForm(undefined)}
    >
      {courseForm && (
        <form key={courseForm.id} className="inline-editor-form" onSubmit={event => saveCourse(event, courseForm)}>
          <fieldset className="textbook-fieldset" disabled={busy}>
            <TextbookFields item={courseForm} />
            <div className="textbook-actions">
              <button type="submit" className="primary">保存教材</button>
              <button type="button" onClick={() => setCourseForm(undefined)}>取消</button>
            </div>
          </fieldset>
        </form>
      )}
    </ModalDialog>
    <ModalDialog
      open={Boolean(sectionForm)}
      title={sectionForm?.name ? "编辑册次" : "新建册次"}
      busy={busy}
      onClose={() => setSectionForm(undefined)}
    >
      {sectionForm && (
        <form key={sectionForm.id} className="inline-editor-form" onSubmit={event => saveSection(event, sectionForm)}>
          <fieldset className="textbook-fieldset" disabled={busy}>
            <TextbookFields item={sectionForm} />
            <div className="textbook-actions">
              <button type="submit" className="primary">{sectionForm.published === false ? "保存草稿" : "保存册次"}</button>
              <button type="button" onClick={() => setSectionForm(undefined)}>取消</button>
            </div>
          </fieldset>
        </form>
      )}
    </ModalDialog>
    <VolumeUnitsModal
      open={Boolean(activeUnitSection)}
      sectionName={activeUnitSection?.name ?? ""}
      initialUnits={activeUnitSection?.collections ?? []}
      choices={choices}
      busy={busy}
      showPublishStatus
      onClose={() => setUnitSection("")}
      onPublishUnit={unit => publishUnits([unit], `已发布卡片库「${unit.name}」`)}
      onSave={units => {
        if (!activeUnitSection) return;
        void save(
          "/course-sections/" + encodeURIComponent(activeUnitSection.id) + "/collections",
          { replace: true, items: units.map((unit, sortOrder) => ({ collectionId: unit.id, unitCode: unit.unitCode, sortOrder })) },
          "已保存单元及顺序", () => setUnitSection(""),
        );
      }}
    />
  </div>;
}
