package workspace

type taskMember struct {
	ID               string `json:"id"`
	Nickname         string `json:"nickname"`
	Username         string `json:"username"`
	SourceServerID   string `json:"source_server_id,omitempty"`
	SourceServerName string `json:"source_server_name,omitempty"`
}

func (s *Store) projectTaskMembers(project string) ([]taskMember, error) {
	rows, err := s.db.Query(`SELECT u.id,u.nickname,u.username,COALESCE(fu.peer_id,''),COALESCE(json_extract(fp.config,'$.name'),'')
		FROM project_members m JOIN users u ON u.id=m.user_id
		LEFT JOIN federation_users fu ON fu.user_id=u.id LEFT JOIN federation_peers fp ON fp.id=fu.peer_id
		WHERE m.project_id=? AND u.disabled=0 AND NOT EXISTS(SELECT 1 FROM deleted_users WHERE user_id=u.id)
		ORDER BY u.nickname,u.username,u.id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []taskMember{}
	for rows.Next() {
		var member taskMember
		if err := rows.Scan(&member.ID, &member.Nickname, &member.Username, &member.SourceServerID, &member.SourceServerName); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}
