package job

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

func gitCommit(ctx context.Context, root, ref string) (string, error) {
	if ref == "" {
		ref = "HEAD"
	}
	out, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("resolve Git revision %q: %w", ref, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func gitFile(ctx context.Context, root, commit, name string, limit int) ([]byte, error) {
	out, err := exec.CommandContext(ctx, "git", "--literal-pathspecs", "-C", root, "ls-tree", "-z", commit, "--", name).Output()
	if err != nil {
		return nil, fmt.Errorf("look up Git path: %w", err)
	}
	entry := strings.TrimSuffix(string(out), "\x00")
	header, path, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(header)
	if !ok || path != name || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" {
		return nil, fmt.Errorf("expected a regular tracked file at this revision")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", root, "cat-file", "blob", fields[2])
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, int64(limit)+1))
	pipe.Close()
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if len(data) > limit {
		return nil, fmt.Errorf("file exceeds remaining bundle capacity")
	}
	return data, waitErr
}
