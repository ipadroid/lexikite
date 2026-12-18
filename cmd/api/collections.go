package main

import (
	"errors"
	"net/http"
	"strings"
)

type Collection struct {
	Deleted         bool     `json:"deleted,omitempty"`
	Restore         bool     `json:"restore,omitempty"`
	Published       bool     `json:"published"`
	SourceID        string   `json:"sourceId,omitempty"`
	CourseSectionID string   `json:"courseSectionId,omitempty"`
	UnitCode        string   `json:"unitCode,omitempty"`
	SortOrder       int      `json:"sortOrder,omitempty"`
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Archived        bool     `json:"archived"`
	Labels          []string `json:"labels,omitempty"`
}

func validateCollection(c *Collection) error {
	c.Name = strings.TrimSpace(c.Name)
	c.CourseSectionID = strings.TrimSpace(c.CourseSectionID)
	c.UnitCode = strings.TrimSpace(c.UnitCode)
	if c.ID == "" || len(c.ID) > 100 || len(c.SourceID) > 100 || len(c.CourseSectionID) > 100 || len([]rune(c.UnitCode)) > 40 || c.SortOrder < 0 || c.Name == "" || len([]rune(c.Name)) > 80 || len([]rune(c.Description)) > 500 {
		return errors.New("卡片库名称必填且不超过80字，简介不超过500字")
	}
	if err := normalizeAndValidateCollectionLabels(&c.Labels); err != nil {
		return err
	}
	return nil
}
func (database *store) collectionRoutes(mux *http.ServeMux) {
	database.courseCatalogRoutes(mux)
	mux.HandleFunc("POST /api/collections", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		var c Collection
		if readJSON(w, r, &c) != nil {
			http.Error(w, "卡片库格式无效", 400)
			return
		}
		if err := validateCollection(&c); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		var previous Collection
		previousExists := database.get("collections", c.ID, &previous) == nil
		if previousExists && previous.Deleted && !c.Deleted && !c.Restore {
			writeJSON(w, 200, previous)
			return
		}
		resolveCollectionLabels(&c, previous)
		c.Restore = false
		if !c.Deleted && c.CourseSectionID != "" {
			if err := database.verifyActiveCourseSection(c.CourseSectionID); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		defer tx.Rollback()
		var detachedCards int64
		if c.Deleted && database.owner != "" {
			detachedCards, err = database.deleteCollectionTx(tx, c)
			if err != nil {
				http.Error(w, "删除失败", 500)
				return
			}
		} else if err := database.putTx(tx, "collections", c.ID, c); err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		if actor, ok := auditActorFromRequest(r); ok {
			if entry, changed := buildCollectionAuditEntry(actor, database.owner, previous, previousExists, c, detachedCards); changed {
				if err := insertAuditLogTx(tx, entry); err != nil {
					http.Error(w, "保存失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		writeJSON(w, 200, c)
	})
}
