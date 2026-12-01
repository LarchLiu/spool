package main

import (
	"context"
	"encoding/json"
	"io"
	"os"

	"spool/internal/taskflow"
	"spool/internal/workspace"
)

func addTaskConfiguration(root *command, out io.Writer) {
	c := root.add("task-config", "Configure project task authority, repository and checks", "Run while the service is stopped. Set admin_ids to one or more active project members in the JSON configuration. Legacy owner_id is accepted when admin_ids is omitted. Execution rights remain separate. Other fields include project_id, version, remote, upstream, target, stage defaults, checks and grants.")
	file := c.flags.String("file", "", "JSON configuration file (required)")
	c.validate = func() error { return required("file", *file) }
	c.run = func(_ context.Context, service *workspace.Service) error {
		body, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		var config taskflow.ProjectConfig
		if err = json.Unmarshal(body, &config); err != nil {
			return err
		}
		saved, err := service.Store.ConfigureProjectTasks(config)
		if err != nil {
			return err
		}
		return writeJSON(out, saved)
	}
}
