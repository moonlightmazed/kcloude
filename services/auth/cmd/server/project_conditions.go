package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	projectConditionCreatorMadeOwner      = "CreatorMadeOwner"
	projectConditionDefaultNamespaces     = "DefaultNamespacesAssigned"
	projectConditionInitialRolesPopulated = "InitialRolesPopulated"
	projectConditionSystemNamespaces      = "SystemNamespacesAssigned"
)

type projectConditionValue struct {
	Type    string
	Status  string
	Reason  string
	Message string
}

func projectConditionTypeForBuiltin(code string) string {
	switch code {
	case "default":
		return projectConditionDefaultNamespaces
	case "system":
		return projectConditionSystemNamespaces
	default:
		return ""
	}
}

func normalizeProjectConditions(raw any) []any {
	switch values := raw.(type) {
	case []any:
		out := make([]any, 0, len(values))
		for _, value := range values {
			if item, ok := value.(map[string]any); ok {
				copied := make(map[string]any, len(item))
				for key, val := range item {
					copied[key] = val
				}
				out = append(out, copied)
			}
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(values))
		for _, item := range values {
			copied := make(map[string]any, len(item))
			for key, val := range item {
				copied[key] = val
			}
			out = append(out, copied)
		}
		return out
	default:
		return []any{}
	}
}

func projectConditionStatus(project map[string]any, conditionType string) string {
	for _, value := range normalizeProjectConditions(project["conditions"]) {
		item := value.(map[string]any)
		if projectConditionText(item["type"]) == conditionType {
			return projectConditionText(item["status"])
		}
	}
	return ""
}

func projectConditionText(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func upsertProjectConditions(project map[string]any, updates []projectConditionValue, now string) bool {
	conditions := normalizeProjectConditions(project["conditions"])
	changed := false
	for _, update := range updates {
		var existing map[string]any
		for _, value := range conditions {
			item := value.(map[string]any)
			if projectConditionText(item["type"]) == update.Type {
				existing = item
				break
			}
		}
		if existing == nil {
			item := map[string]any{
				"type":               update.Type,
				"status":             update.Status,
				"lastUpdateTime":     now,
				"lastTransitionTime": now,
			}
			if update.Reason != "" {
				item["reason"] = update.Reason
			}
			if update.Message != "" {
				item["message"] = update.Message
			}
			conditions = append(conditions, item)
			changed = true
			continue
		}
		oldStatus := projectConditionText(existing["status"])
		oldReason := projectConditionText(existing["reason"])
		oldMessage := projectConditionText(existing["message"])
		if oldStatus == update.Status && oldReason == update.Reason && oldMessage == update.Message {
			continue
		}
		existing["status"] = update.Status
		existing["lastUpdateTime"] = now
		if oldStatus != update.Status {
			existing["lastTransitionTime"] = now
		}
		if update.Reason == "" {
			delete(existing, "reason")
		} else {
			existing["reason"] = update.Reason
		}
		if update.Message == "" {
			delete(existing, "message")
		} else {
			existing["message"] = update.Message
		}
		changed = true
	}
	project["conditions"] = conditions
	return changed
}

func saveProjectConditions(ctx context.Context, conn *sql.DB, projectID uint64, updates ...projectConditionValue) (bool, error) {
	if conn == nil || projectID == 0 || len(updates) == 0 {
		return false, nil
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT data FROM `security_projects` WHERE id = ? FOR UPDATE", projectID).Scan(&raw); err != nil {
		return false, err
	}
	project := map[string]any{}
	if err := json.Unmarshal(raw, &project); err != nil {
		return false, err
	}
	if !upsertProjectConditions(project, updates, time.Now().Format("2006-01-02 15:04:05")) {
		return false, nil
	}
	updated, err := json.Marshal(project)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE `security_projects` SET data = ? WHERE id = ?", updated, projectID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func markProjectInitialRoles(ctx context.Context, conn *sql.DB, projectID uint64) error {
	_, err := saveProjectConditions(ctx, conn, projectID,
		projectConditionValue{
			Type:    projectConditionCreatorMadeOwner,
			Status:  "True",
			Reason:  "OwnerBound",
			Message: "创建者已获得 project-owner 角色",
		},
		projectConditionValue{
			Type:    projectConditionInitialRolesPopulated,
			Status:  "True",
			Reason:  "RolesSynced",
			Message: "初始 Project 角色已同步",
		},
	)
	return err
}
