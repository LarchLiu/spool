package workspace

import (
	"context"
	"strings"
)

type remoteAgentCallGroupKey struct {
	server, conversation, task string
}

func remoteAgentGroupKey(call remoteAgentCall) remoteAgentCallGroupKey {
	key := remoteAgentCallGroupKey{server: call.Server, conversation: call.Task.Conversation}
	if key.conversation == "" {
		key.task = call.Task.ID
	}
	return key
}

// decorateRemoteAgentCalls 基于当前调用者的完整回执账本，而非近期窗口。
// 每个不同任务占一轮，按首次回执插入顺序编号；状态刷新不改变轮次。
// 本函数不恢复任务权限或输出；无匹配账本的原生历史快照不提供完整元数据。
func (s *Store) decorateRemoteAgentCalls(ctx context.Context, user, origin string, calls []remoteAgentCall) error {
	if len(calls) == 0 {
		return nil
	}
	// 窗口函数先计算完整组，首轮离开 API 窗口后仍能提供原始标题。
	rows, err := s.db.QueryContext(ctx, `WITH receipts AS (
		SELECT peer_id AS server,COALESCE(json_extract(body,'$.task.conversation_id'),'') AS conversation,
			COALESCE(json_extract(body,'$.task.task_id'),'') AS task_id,rowid AS sequence,
			COALESCE(json_extract(body,'$.title'),'') AS title,COALESCE(json_extract(body,'$.message'),'') AS message
		FROM federation_agent_calls WHERE user_id=? AND origin_chat=?
	), unique_tasks AS (
		SELECT *,ROW_NUMBER() OVER (PARTITION BY server,conversation,task_id ORDER BY sequence) AS receipt_number FROM receipts
	), rounds AS (
		SELECT *,ROW_NUMBER() OVER delegation AS round_number,COUNT(*) OVER delegation_all AS total_rounds,
			FIRST_VALUE(CASE WHEN TRIM(title)<>'' THEN title ELSE message END) OVER delegation_all AS group_title
		FROM unique_tasks WHERE receipt_number=1
		WINDOW delegation AS (PARTITION BY server,conversation,CASE WHEN conversation='' THEN task_id ELSE '' END ORDER BY sequence),
			delegation_all AS (delegation ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)
	)
	SELECT server,conversation,task_id,group_title,round_number,total_rounds FROM rounds`, user, origin)
	if err != nil {
		return err
	}
	defer rows.Close()
	// 窗口外的同属回执仅提供计数和首轮标题，不成为可执行引用；
	// SQL 限制用户与父会话，不能混入其他调用者的元数据。
	indices := make(map[remoteAgentCallGroupKey]map[string]int)
	for i, call := range calls {
		key := remoteAgentGroupKey(call)
		if indices[key] == nil {
			indices[key] = make(map[string]int)
		}
		if !call.HistoryOnly {
			indices[key][call.Task.ID] = i
		}
	}
	for rows.Next() {
		var server, conversation, task, title string
		var round, total int
		if err := rows.Scan(&server, &conversation, &task, &title, &round, &total); err != nil {
			return err
		}
		key := remoteAgentCallGroupKey{server: server, conversation: conversation}
		if conversation == "" {
			key.task = task
		}
		if i, ok := indices[key][task]; ok {
			calls[i].GroupTitle = remoteAgentGroupTitle(title)
			calls[i].RoundNumber, calls[i].TotalRounds = round, total
			// 也覆盖中间轮次缺失，而不只是缺少较早轮次。
			calls[i].HistoryTruncated = len(indices[key]) < total
		}
	}
	return rows.Err()
}

// 与各客户端一致，只取首行首句，并按 Unicode 字符限制标题长度。
func remoteAgentGroupTitle(value string) string {
	line := strings.TrimSpace(value)
	if at := strings.IndexAny(line, "\r\n"); at >= 0 {
		line = line[:at]
	}
	characters := []rune(line)
	for i, r := range characters {
		if strings.ContainsRune("。！？", r) || strings.ContainsRune(".!?", r) && (i+1 == len(characters) || strings.TrimSpace(string(characters[i+1])) == "") {
			line = string(characters[:i+1])
			break
		}
	}
	line = strings.Join(strings.Fields(line), " ")
	characters = []rune(line)
	if len(characters) > 80 {
		return string(characters[:79]) + "…"
	}
	return line
}
