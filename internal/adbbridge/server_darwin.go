//go:build darwin && !ios

package adbbridge

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
)

// Starting ADB directly makes its shared daemon a member of Spool's resource
// coalition, even after setsid or a responsibility disclaimer. loginwindow then
// keeps Spool in the Dock after Quit. A transient launchd job gives the startup
// client and daemon their own coalition. No LaunchAgent or login item is saved.
// Pairing codes and ordinary ADB I/O still use the existing exec.Cmd transport.
func (c CLI) prepareServer(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.Command(c.Path, "start-server")
	cmd.Env = append(os.Environ(), c.Env...)
	if cmd.Err != nil {
		return cmd.Err
	}
	client, err := loadADBLaunchd()
	if err == nil {
		err = client.run(ctx, cmd)
	}
	if err != nil {
		return fmt.Errorf("start shared ADB server independently: %w", err)
	}
	return nil
}

// launch.h's dictionary API sends the job and its environment directly to
// launchd. In particular, credentials in the inherited environment never go
// through command-line arguments, a plist file or diagnostic output.
type adbLaunchd struct {
	mu        sync.Mutex // Serialize launch_msg's process-wide connection.
	alloc     func(int32) uintptr
	free      func(uintptr)
	newString func(string) uintptr
	newBool   func(bool) uintptr
	insert    func(uintptr, uintptr, string) bool
	lookup    func(uintptr, string) uintptr
	arraySet  func(uintptr, uintptr, uint64) bool
	dataType  func(uintptr) int32
	integer   func(uintptr) int64
	errno     func(uintptr) int32
	message   func(uintptr) uintptr
}

var loadADBLaunchd = sync.OnceValues(func() (*adbLaunchd, error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	client := &adbLaunchd{}
	for _, binding := range []struct {
		name string
		fn   any
	}{
		{"launch_data_alloc", &client.alloc},
		{"launch_data_free", &client.free},
		{"launch_data_new_string", &client.newString},
		{"launch_data_new_bool", &client.newBool},
		{"launch_data_dict_insert", &client.insert},
		{"launch_data_dict_lookup", &client.lookup},
		{"launch_data_array_set_index", &client.arraySet},
		{"launch_data_get_type", &client.dataType},
		{"launch_data_get_integer", &client.integer},
		{"launch_data_get_errno", &client.errno},
		{"launch_msg", &client.message},
	} {
		address, err := purego.Dlsym(lib, binding.name)
		if err != nil {
			_ = purego.Dlclose(lib)
			return nil, err
		}
		purego.RegisterFunc(binding.fn, address)
	}
	// Keep libSystem open for these process-lifetime function bindings.
	return client, nil
})

const launchDictionary, launchArray, launchErrno = 1, 2, 9

// request consumes value; a successful response must be freed by the caller.
func (c *adbLaunchd) request(key string, value uintptr) (uintptr, error) {
	request := c.alloc(launchDictionary)
	c.insert(request, value, key)
	defer c.free(request)
	c.mu.Lock()
	response := c.message(request)
	c.mu.Unlock()
	if response == 0 {
		return 0, errors.New("launchd did not respond")
	}
	if c.dataType(response) == launchErrno {
		code := c.errno(response)
		if code != 0 {
			c.free(response)
			return 0, syscall.Errno(code)
		}
	}
	return response, nil
}

func (c *adbLaunchd) run(ctx context.Context, cmd *exec.Cmd) (runErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Validate C strings before making a job. Never truncate an argument or
	// an environment value at a NUL byte.
	for _, value := range append(append([]string{cmd.Path}, cmd.Args...), cmd.Environ()...) {
		if strings.ContainsRune(value, 0) {
			return syscall.EINVAL
		}
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	label := fmt.Sprintf("com.cloudgeek.spool.adb-start.%d.%x", os.Getpid(), nonce)
	job := c.alloc(launchDictionary)
	c.insert(job, c.newString(label), "Label")
	c.insert(job, c.newString(cmd.Path), "Program")
	c.insert(job, c.newBool(true), "RunAtLoad")
	c.insert(job, c.newBool(true), "AbandonProcessGroup")
	c.insert(job, c.newString(os.DevNull), "StandardOutPath")
	c.insert(job, c.newString(os.DevNull), "StandardErrorPath")
	arguments := c.alloc(launchArray)
	for index, argument := range cmd.Args {
		c.arraySet(arguments, c.newString(argument), uint64(index))
	}
	c.insert(job, arguments, "ProgramArguments")
	environment := c.alloc(launchDictionary)
	for _, entry := range cmd.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			c.insert(environment, c.newString(value), key)
		}
	}
	c.insert(job, environment, "EnvironmentVariables")
	directory := cmd.Dir
	if directory == "" {
		directory, _ = os.Getwd()
	}
	if directory != "" {
		c.insert(job, c.newString(directory), "WorkingDirectory")
	}
	response, err := c.request("SubmitJob", job)
	if err != nil {
		return err
	}
	c.free(response)
	defer func() {
		if err := c.removeJob(label); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("remove transient ADB startup job %s: %w", label, err))
		}
	}()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		response, err := c.request("GetJob", c.newString(label))
		if err != nil {
			return err
		}
		pid := c.lookup(response, "PID")
		status := c.lookup(response, "LastExitStatus")
		finished := pid == 0 && status != 0
		var exit int64
		if finished {
			exit = c.integer(status)
		}
		c.free(response)
		if finished {
			if exit != 0 {
				return fmt.Errorf("ADB startup job exited with status %d", exit)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *adbLaunchd) removeJob(label string) error {
	response, err := c.request("RemoveJob", c.newString(label))
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err != nil && !errors.Is(err, syscall.EINPROGRESS) {
		return err
	}
	if err == nil {
		c.free(response)
	}
	// RemoveJob may acknowledge the request while launchd is still stopping
	// the process. Wait for the job to disappear even after the caller canceled.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		response, err := c.request("GetJob", c.newString(label))
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if err != nil {
			return err
		}
		c.free(response)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
