package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

var (
	templateNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	questionVarPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	templateVarPattern  = regexp.MustCompile(`\{\{\s*\.?([A-Za-z_][A-Za-z0-9_]*)\s*\}\}|\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
)

func normalizeTemplateQuestions(raw any) ([]map[string]any, error) {
	list := asList(raw)
	out := make([]map[string]any, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		question := asMap(item)
		variable := strings.TrimSpace(text(question["variable"]))
		if !questionVarPattern.MatchString(variable) {
			return nil, errUnprocessable("模板问题变量名不合法: %q", variable)
		}
		if seen[variable] {
			return nil, errUnprocessable("模板问题变量重复: %s", variable)
		}
		seen[variable] = true
		questionType := strings.ToLower(mapString(question, "type", "string"))
		switch questionType {
		case "string", "password", "int", "integer", "bool", "boolean", "select", "multiline":
		default:
			return nil, errUnprocessable("模板问题 %s 类型不支持: %s", variable, questionType)
		}
		if questionType == "select" && len(mapStrings(question, "options")) == 0 {
			return nil, errUnprocessable("模板问题 %s 缺少 options", variable)
		}
		question["type"] = questionType
		if _, ok := question["required"]; !ok {
			question["required"] = false
		}
		out = append(out, question)
	}
	return out, nil
}

func normalizeTemplateMembers(raw any) ([]map[string]any, error) {
	list := asList(raw)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		member := asMap(item)
		permission := strings.ToLower(strings.TrimSpace(text(member["permission"])))
		roleTemplate := strings.TrimSpace(text(member["roleTemplateName"]))
		switch permission {
		case "owner", "cluster-owner":
			permission = "owner"
			if roleTemplate == "" {
				roleTemplate = "cluster-owner"
			}
		case "member", "cluster-member":
			permission = "member"
			if roleTemplate == "" {
				roleTemplate = "cluster-member"
			}
		case "readonly", "read-only", "viewer":
			permission = "readonly"
			if roleTemplate == "" {
				roleTemplate = "read-only"
			}
		default:
			if permission == "" && roleTemplate != "" {
				permission = "member"
			} else {
				return nil, errUnprocessable("模板成员权限不支持: %q", permission)
			}
		}
		member["permission"] = permission
		member["roleTemplateName"] = roleTemplate
		if mapString(member, "resourceType", "") == "" {
			member["resourceType"] = "cluster"
		}
		out = append(out, member)
	}
	return out, nil
}

func templateSpec(body map[string]any) map[string]any {
	spec := mapMap(body, "spec")
	if len(spec) == 0 {
		spec = map[string]any{}
		if raw, ok := body["clusterSpec"]; ok {
			spec["clusterSpec"] = asMap(raw)
		}
		if raw, ok := body["questions"]; ok {
			spec["questions"] = raw
		}
	}
	if _, ok := spec["questions"]; !ok {
		if raw, ok := body["questions"]; ok {
			spec["questions"] = raw
		}
	}
	return spec
}

func (a *provisioningApp) findTemplate(ctx context.Context, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_cluster_templates", id)
		return id, data, err
	}
	id, data, err := a.loadByName(ctx, "provisioning_cluster_templates", strings.TrimSpace(ref))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("集群模板不存在")
	}
	return id, data, err
}

func (a *provisioningApp) listClusterTemplates(ctx context.Context, c *app.RequestContext) {
	rows, err := a.listRows(ctx, "provisioning_cluster_templates", "")
	if err != nil {
		writeError(c, err)
		return
	}
	response.List(c, rows, int64(len(rows)), 1, max(1, len(rows)))
}

func (a *provisioningApp) createClusterTemplate(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name := strings.TrimSpace(text(body["name"]))
	if !templateNamePattern.MatchString(name) {
		writeError(c, errUnprocessable("模板名称必须为 1-63 位小写字母、数字或连字符"))
		return
	}
	if _, _, err := a.findTemplate(ctx, name); err == nil {
		writeError(c, errConflict("集群模板 %s 已存在", name))
		return
	}
	spec := templateSpec(body)
	questions, err := normalizeTemplateQuestions(spec["questions"])
	if err != nil {
		writeError(c, err)
		return
	}
	spec["questions"] = questions
	if _, ok := spec["clusterSpec"]; !ok {
		spec["clusterSpec"] = map[string]any{}
	}
	members, err := normalizeTemplateMembers(body["members"])
	if err != nil {
		writeError(c, err)
		return
	}
	actor := requestActor(c)
	if actor == "" {
		actor = "system"
	}
	record := map[string]any{
		"name": name, "displayName": mapString(body, "displayName", name),
		"description": text(body["description"]), "creator": actor,
		"spec": spec, "members": members, "defaultRevision": 1,
		"createdAt": nowRFC(), "updatedAt": nowRFC(),
	}
	id, err := a.insert(ctx, "provisioning_cluster_templates", name, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	revision := map[string]any{
		"templateName": name, "revision": 1, "spec": spec,
		"questions": questions, "createdAt": nowRFC(), "createdBy": actor,
	}
	if _, err := a.insert(ctx, "provisioning_cluster_template_revisions", fmt.Sprintf("%s-rev1", name), revision); err != nil {
		_ = a.deleteRow(ctx, "provisioning_cluster_templates", id)
		writeError(c, err)
		return
	}
	response.Created(c, record)
}

func (a *provisioningApp) getClusterTemplate(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findTemplate(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, record)
}

func (a *provisioningApp) nextTemplateRevision(ctx context.Context, templateName string) int {
	rows, _ := a.listRows(ctx, "provisioning_cluster_template_revisions", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.templateName')) = ?", templateName)
	maxRevision := 0
	for _, row := range rows {
		if n := mapInt(row, "revision", 0); n > maxRevision {
			maxRevision = n
		}
	}
	return maxRevision + 1
}

func (a *provisioningApp) updateClusterTemplate(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findTemplate(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if name := strings.TrimSpace(text(body["name"])); name != "" && name != text(record["name"]) {
		writeError(c, errUnprocessable("模板名称创建后不可修改"))
		return
	}
	if _, has := body["displayName"]; has {
		record["displayName"] = text(body["displayName"])
	}
	if _, has := body["description"]; has {
		record["description"] = text(body["description"])
	}
	if rawMembers, has := body["members"]; has {
		members, err := normalizeTemplateMembers(rawMembers)
		if err != nil {
			writeError(c, err)
			return
		}
		record["members"] = members
	}
	if rawSpec, has := body["spec"]; has || body["questions"] != nil {
		spec := asMap(rawSpec)
		if len(spec) == 0 {
			spec = mapMap(record, "spec")
			if rawQuestions, ok := body["questions"]; ok {
				spec["questions"] = rawQuestions
			}
		}
		questions, err := normalizeTemplateQuestions(spec["questions"])
		if err != nil {
			writeError(c, err)
			return
		}
		spec["questions"] = questions
		if _, ok := spec["clusterSpec"]; !ok {
			spec["clusterSpec"] = mapMap(mapMap(record, "spec"), "clusterSpec")
		}
		record["spec"] = spec
		next := a.nextTemplateRevision(ctx, text(record["name"]))
		revision := map[string]any{
			"templateName": text(record["name"]), "revision": next, "spec": spec,
			"questions": questions, "createdAt": nowRFC(), "createdBy": requestActor(c),
		}
		if _, err := a.insert(ctx, "provisioning_cluster_template_revisions", fmt.Sprintf("%s-rev%d", text(record["name"]), next), revision); err != nil {
			writeError(c, err)
			return
		}
		record["defaultRevision"] = next
	}
	record["updatedAt"] = nowRFC()
	if err := a.update(ctx, "provisioning_cluster_templates", id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, record)
}

func (a *provisioningApp) deleteClusterTemplate(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findTemplate(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	clusters, _ := a.listRows(ctx, "provisioning_clusters", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.templateName')) = ?", text(record["name"]))
	if len(clusters) > 0 {
		writeError(c, errConflict("集群模板仍被 %d 个集群引用，不能删除", len(clusters)))
		return
	}
	revisions, _ := a.listRows(ctx, "provisioning_cluster_template_revisions", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.templateName')) = ?", text(record["name"]))
	for _, revision := range revisions {
		_ = a.deleteRow(ctx, "provisioning_cluster_template_revisions", asUint64(revision["_id"]))
	}
	if err := a.deleteRow(ctx, "provisioning_cluster_templates", id); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

func (a *provisioningApp) findTemplateRevision(ctx context.Context, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_cluster_template_revisions", id)
		return id, data, err
	}
	id, data, err := a.loadByName(ctx, "provisioning_cluster_template_revisions", strings.TrimSpace(ref))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("集群模板修订不存在")
	}
	return id, data, err
}

func (a *provisioningApp) listTemplateRevisions(ctx context.Context, c *app.RequestContext) {
	rows, err := a.listRows(ctx, "provisioning_cluster_template_revisions", "")
	if err != nil {
		writeError(c, err)
		return
	}
	if templateName := strings.TrimSpace(string(c.Query("templateName"))); templateName != "" {
		filtered := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if text(row["templateName"]) == templateName {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	response.List(c, rows, int64(len(rows)), 1, max(1, len(rows)))
}

func (a *provisioningApp) createTemplateRevision(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	templateName := strings.TrimSpace(text(body["templateName"]))
	if templateName == "" {
		writeError(c, errUnprocessable("缺少 templateName"))
		return
	}
	if _, _, err := a.findTemplate(ctx, templateName); err != nil {
		writeError(c, err)
		return
	}
	spec := templateSpec(body)
	questions, err := normalizeTemplateQuestions(spec["questions"])
	if err != nil {
		writeError(c, err)
		return
	}
	spec["questions"] = questions
	if _, ok := spec["clusterSpec"]; !ok {
		spec["clusterSpec"] = map[string]any{}
	}
	revisionNo := mapInt(body, "revision", 0)
	if revisionNo <= 0 {
		revisionNo = a.nextTemplateRevision(ctx, templateName)
	}
	revName := fmt.Sprintf("%s-rev%d", templateName, revisionNo)
	if _, _, err := a.findTemplateRevision(ctx, revName); err == nil {
		writeError(c, errConflict("模板修订 %s 已存在", revName))
		return
	}
	record := map[string]any{
		"templateName": templateName, "revision": revisionNo, "spec": spec,
		"questions": questions, "createdAt": nowRFC(), "createdBy": requestActor(c),
	}
	id, err := a.insert(ctx, "provisioning_cluster_template_revisions", revName, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	response.Created(c, record)
}

func (a *provisioningApp) getTemplateRevision(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findTemplateRevision(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, record)
}

func (a *provisioningApp) updateTemplateRevision(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findTemplateRevision(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if templateName := strings.TrimSpace(text(body["templateName"])); templateName != "" && templateName != text(record["templateName"]) {
		writeError(c, errUnprocessable("templateName 创建后不可修改"))
		return
	}
	if revision := mapInt(body, "revision", 0); revision > 0 && revision != mapInt(record, "revision", 0) {
		writeError(c, errUnprocessable("revision 创建后不可修改"))
		return
	}
	if rawSpec, has := body["spec"]; has || body["questions"] != nil {
		spec := asMap(rawSpec)
		if len(spec) == 0 {
			spec = mapMap(record, "spec")
			if rawQuestions, ok := body["questions"]; ok {
				spec["questions"] = rawQuestions
			}
		}
		questions, err := normalizeTemplateQuestions(spec["questions"])
		if err != nil {
			writeError(c, err)
			return
		}
		spec["questions"] = questions
		record["spec"] = spec
		record["questions"] = questions
	}
	record["updatedAt"] = nowRFC()
	if err := a.update(ctx, "provisioning_cluster_template_revisions", id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, record)
}

func (a *provisioningApp) deleteTemplateRevision(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findTemplateRevision(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if _, template, err := a.findTemplate(ctx, text(record["templateName"])); err == nil {
		if mapInt(template, "defaultRevision", 0) == mapInt(record, "revision", 0) {
			writeError(c, errConflict("默认模板修订不能删除"))
			return
		}
	}
	if err := a.deleteRow(ctx, "provisioning_cluster_template_revisions", id); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

func resolveQuestionValues(questions []map[string]any, answers map[string]any) ([]map[string]any, []string, map[string]any) {
	rendered := make([]map[string]any, 0, len(questions))
	missing := make([]string, 0)
	values := map[string]any{}
	for _, question := range questions {
		copyQuestion := map[string]any{}
		for k, v := range question {
			copyQuestion[k] = v
		}
		variable := text(question["variable"])
		value, provided := answers[variable]
		if !provided || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
			value = question["default"]
			provided = value != nil && strings.TrimSpace(fmt.Sprint(value)) != ""
		}
		if mapBool(question, "required", false) && (!provided || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "") {
			missing = append(missing, variable)
			copyQuestion["missing"] = true
		}
		copyQuestion["value"] = value
		values[variable] = value
		rendered = append(rendered, copyQuestion)
	}
	return rendered, missing, values
}

func (a *provisioningApp) listTemplateQuestions(ctx context.Context, c *app.RequestContext) {
	_, revision, err := a.findTemplateRevision(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	body, _ := decodeBody(c)
	answers := mapMap(body, "answers")
	questions := make([]map[string]any, 0)
	for _, item := range asList(revision["questions"]) {
		questions = append(questions, asMap(item))
	}
	rendered, missing, values := resolveQuestionValues(questions, answers)
	response.OK(c, map[string]any{
		"templateName": text(revision["templateName"]), "revision": mapInt(revision, "revision", 0),
		"questions": rendered, "missing": missing, "values": values,
	})
}

func deepCopyValue(value any) any {
	raw, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return value
	}
	return out
}

func renderTemplateValue(value any, values map[string]any) any {
	switch typed := value.(type) {
	case string:
		return templateVarPattern.ReplaceAllStringFunc(typed, func(match string) string {
			sub := templateVarPattern.FindStringSubmatch(match)
			key := ""
			if len(sub) > 1 {
				key = sub[1]
			}
			if key == "" && len(sub) > 2 {
				key = sub[2]
			}
			if v, ok := values[key]; ok && v != nil {
				return fmt.Sprint(v)
			}
			return match
		})
	case map[string]any:
		out := map[string]any{}
		for k, v := range typed {
			out[k] = renderTemplateValue(v, values)
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, renderTemplateValue(item, values))
		}
		return out
	default:
		return value
	}
}

func (a *provisioningApp) createClusterFromTemplate(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	templateRef := text(body["templateName"])
	if templateRef == "" {
		templateRef = text(body["templateId"])
	}
	if templateRef == "" {
		writeError(c, errUnprocessable("缺少 templateName"))
		return
	}
	_, template, err := a.findTemplate(ctx, templateRef)
	if err != nil {
		writeError(c, err)
		return
	}
	revisionNo := mapInt(body, "revision", 0)
	if revisionNo <= 0 {
		revisionNo = mapInt(template, "defaultRevision", 1)
	}
	revName := fmt.Sprintf("%s-rev%d", text(template["name"]), revisionNo)
	_, revision, err := a.findTemplateRevision(ctx, revName)
	if err != nil {
		writeError(c, err)
		return
	}
	answers := mapMap(body, "answers")
	questions := make([]map[string]any, 0)
	for _, item := range asList(revision["questions"]) {
		questions = append(questions, asMap(item))
	}
	_, missing, values := resolveQuestionValues(questions, answers)
	if len(missing) > 0 {
		writeError(c, errUnprocessable("缺少必填模板问答: %s", strings.Join(missing, ", ")))
		return
	}
	spec := mapMap(revision, "spec")
	clusterSpec := mapMap(spec, "clusterSpec")
	if len(clusterSpec) == 0 {
		clusterSpec = mapMap(spec, "clusterSpec")
	}
	rendered := asMap(renderTemplateValue(deepCopyValue(clusterSpec), values))
	if len(rendered) == 0 {
		rendered = map[string]any{}
	}
	for _, key := range []string{"name", "description", "labels", "annotations", "kubernetesVersion", "cloudCredentialName", "fleetWorkspaceName", "defaultPodSecurityAdmissionConfigurationTemplateName", "enableNetworkPolicy", "agentEnvVars", "agentDeploymentCustomization", "paused", "rkeConfig"} {
		if value, ok := body[key]; ok && value != nil {
			rendered[key] = value
		}
	}
	if name := strings.TrimSpace(text(rendered["name"])); name == "" {
		writeError(c, errUnprocessable("缺少集群名称 name"))
		return
	}
	rendered["_templateName"] = text(template["name"])
	rendered["_templateRevision"] = revisionNo
	cluster, err := a.createClusterInternal(ctx, c, rendered, true, asList(template["members"]))
	if err != nil {
		writeError(c, err)
		return
	}
	response.Created(c, cluster)
}
