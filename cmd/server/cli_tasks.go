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
	c := root.add("task-config", "Configure project task authority, repository and checks", "Run while the service is stopped. The owner is an existing project member; execution rights remain separate. Configuration is JSON, with owner_id, project_id, remote, upstream, target, stage defaults, checks and grants.")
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
