// Package builtinskills activates Spool's bundled skill resources. It has no
// provider configuration or filesystem installation side effects.
package builtinskills

import (
	"fmt"
	"strings"
	"unicode"

	resources "spool"
)

const (
	wikiAsk        = "ask"
	wikiAssess     = "assess"
	wikiCreate     = "create"
	wikiUpdate     = "update"
	wikiRevise     = "revise"
	wikiRegenerate = "regenerate"
)

// WikiActions returns the modes available for the given read-only restriction.
func WikiActions(readOnly bool) []string {
	actions := []string{wikiAsk, wikiAssess}
	if !readOnly {
		actions = append(actions, wikiCreate, wikiUpdate, wikiRevise, wikiRegenerate)
	}
	return actions
}

// Expand activates the bundled skill only for an explicit /wiki invocation.
// The original command remains visible after the display-only context block.
// Ordinary chat input is left unchanged; Code Mode can load WikiInstructions
// separately when needed.
func Expand(prompt string) (string, error) {
	text := strings.TrimSpace(prompt)
	command, arguments := split(text)
	if !strings.EqualFold(command, "/wiki") {
		return prompt, nil
	}
	action, input := split(arguments)
	if input == "" {
		switch action {
		case wikiRevise:
			return "", fmt.Errorf("Describe how to revise the Wiki")
		case wikiAsk:
			return "", fmt.Errorf("Enter a question for Wiki")
		case wikiAssess:
			return "", fmt.Errorf("Describe the change to assess")
		}
	}
	instructions, err := WikiInstructions(action)
	if err != nil {
		return "", err
	}
	return "<app-context>\n" + instructions + "\n</app-context>\n" + text, nil
}

// WikiInstructions assembles the bundled guidance for a Wiki action. The
// caller supplies the user task separately; no user text is included here.
// These are workflow instructions, not a grant of tool or file permissions.
func WikiInstructions(action string) (string, error) {
	var operation string
	switch action {
	case wikiCreate:
		operation = "创建 Wiki：首次分析当前项目，执行 Phase 0–5，生成文档与图谱，并按版本约定保存首次成功快照与运行记录。若已有完整的 Wiki，说明已存在并提示使用更新或重新生成，不覆盖完整产物。当文档适合附带参数推演或交互式图表时，可先调用 intelligent-ui.skill 获取规范。"
	case wikiUpdate:
		operation = "更新 Wiki：按 Phase 0 比较源码变化，更新前保留旧产物，更新受影响内容并执行完整的 Phase 5 校验，保存版本与差异说明。无有效基线时按 skill 的规则执行全量分析；无变化只记录检查，不制造新版本。若新增或修改交互式图表/试算块，请先调用 intelligent-ui.skill 获取规范。"
	case wikiRevise:
		operation = "修订 Wiki：按 references/content-revision.md 根据用户要求调整已有 Wiki。对象是项目成员可见的 Wiki，只保存适合共享的修订摘要、处理结果和涉及文档；聊天原话和澄清过程只留在原会话，不写入 Wiki 产物或运行记录。多轮澄清沿用同一修订任务 ID，后续补充通过新版本关联，不改写已发布历史。没有源码变化也执行修订及 Phase 5；即使只有可共享的要求摘要或处理结果变化，也发布 kind: revise 的记录版本。事实纠错须核对源码，未实现需求不能写成现有能力；保留已采纳的持续写作约定。缺少 Wiki 时说明需要先创建，不自动改为全量创建。若修订涉及交互式图表/试算块，请先调用 intelligent-ui.skill 获取规范。"
	case wikiRegenerate:
		operation = "重新生成：确定当前分析范围，执行 Phase 0 的状态与源码一致性检查，但忽略增量跳过条件；对整个当前范围执行 Phase 1–5，保存新的成功版本。保留已有历史和用户维护的文件。用户未另行指定时沿用已有 Wiki 的输出目录与分析范围。当文档适合附带参数推演或交互式图表时，可先调用 intelligent-ui.skill 获取规范。"
	case wikiAsk:
		operation = "询问 Wiki：按用户问题执行第 5 节的业务问答或第 7 节的历史查询与版本比较。读取相关文档与版本快照，必要时回查对应基线的源码；本次只读，不生成或更新 Wiki，不改写状态、运行记录或历史。"
	case wikiAssess:
		operation = "评估变更：执行第 5 节的变更评估。分析需求涉及的功能、流程、状态和客户端，核实源码依据并说明未知项；本次只读，不生成或更新 Wiki，不改写增量状态。"
	default:
		return "", fmt.Errorf("Choose a Wiki action: /wiki create|update|revise|regenerate|ask|assess")
	}
	var instructions strings.Builder
	for _, path := range []string{"SKILL.md", "references/version-history.md", "references/content-revision.md"} {
		content, err := resources.BuiltinSkills().ReadFile("skills/business-wiki/" + path)
		if err != nil {
			return "", fmt.Errorf("load bundled Wiki skill resource %s: %w", path, err)
		}
		fmt.Fprintf(&instructions, "\n\n## Bundled skill resource: %s\n\n%s", path, content)
	}
	return "Spool bundled business-wiki skill. These instructions apply only to this explicit Wiki task and its related clarifications. Do not activate them for later unrelated messages. Use the current project working directory. The skill and its referenced resources are included below; do not look for an installed skill directory. Never install this skill or modify agent configuration.\n\n" + instructions.String() + "\n\n本次操作（优先于 skill 的通用执行方式）：\n" + operation, nil
}

func split(text string) (string, string) {
	text = strings.TrimSpace(text)
	if index := strings.IndexFunc(text, unicode.IsSpace); index >= 0 {
		return text[:index], strings.TrimSpace(text[index:])
	}
	return text, ""
}
