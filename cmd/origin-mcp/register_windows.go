package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const removeAppSource = `#include <Origin.h>

int origin_mcp_remove_app()
{
    char name[MAXLINE];
    if (!LT_get_str("mcpAppName$", name, MAXLINE))
        return -1;
    return okutil_uninstall_package_file(name);
}
`

func manageRegisteredApps(origin, upstream string, names [2]string, remove bool, output io.Writer) error {
	path, err := filepath.Abs(origin)
	if err != nil {
		return err
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Base(path), "Origin64.exe") {
		return errors.New("--origin-exe must point to the installed Origin64.exe")
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return err
	}
	root := filepath.Join(local, "OriginLab", "Apps")
	mutexName := windows.StringToUTF16Ptr(`Local\OriginMCP-OriginAppsInstaller`)
	mutex, err := windows.CreateMutex(nil, false, mutexName)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	defer windows.CloseHandle(mutex)
	result, err := windows.WaitForSingleObject(mutex, 0)
	if err != nil {
		return err
	}
	if result != windows.WAIT_OBJECT_0 && result != windows.WAIT_ABANDONED {
		return errors.New("another Origin MCP installation or removal is in progress")
	}
	defer windows.ReleaseMutex(mutex)

	stageRoot := ""
	if !remove {
		if err := os.MkdirAll(root, 0755); err != nil {
			return err
		}
		stageRoot = root
	}
	stage, err := os.MkdirTemp(stageRoot, ".origin-mcp-apps-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if strings.ContainsAny(stage, "\"\r\n%") {
		return errors.New("the Windows temporary path cannot be represented in a LabTalk command")
	}
	status := "registered"
	if remove {
		status = "removed"
		err = removeOwnedApps(path, root, stage, names)
	} else {
		err = registerApps(path, root, stage, upstream, names)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{"status": status, "apps": names, "app_root": root})
}

func registerApps(origin, root, stage, upstream string, names [2]string) error {
	registered, err := originAppNames(root)
	if err != nil {
		return err
	}
	for _, name := range names {
		if registered[strings.ToLower(name)] {
			return fmt.Errorf("already registered: %s", name)
		}
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			if err != nil {
				return err
			}
			return fmt.Errorf("existing App folder %q", filepath.Join(root, name))
		}
	}
	if err := stageOriginApps(stage, upstream, names); err != nil {
		return err
	}
	var pack, install strings.Builder
	for _, name := range names {
		archive := filepath.Join(stage, name+".opx")
		fmt.Fprintf(&pack, `mkOPX app:="%s" opx:="%s"; `, name, archive)
		fmt.Fprintf(&install, `instOPX fname:="%s" verbose:=0; `, archive)
	}
	if err := packFromAppsRoot(origin, root, stage, names, pack.String()); err != nil {
		return err
	}
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(stage, name+".opx")); err != nil || info.Size() == 0 {
			return fmt.Errorf("Origin did not create the OPX for %q", name)
		}
	}
	err = runOriginAppJob(origin, stage, "register", install.String())
	if err == nil {
		err = verifyRegisteredApps(root, names)
	}
	if err == nil {
		// Origin unpacks only App assets. Both entry points use the same release binary.
		err = copyInstaller(filepath.Join(root, names[1]))
	}
	if err != nil {
		return errors.Join(err, removeOwnedApps(origin, root, stage, names))
	}
	return nil
}

func packFromAppsRoot(origin, root, stage string, names [2]string, script string) (err error) {
	// Packaging from Apps stores App-relative paths in the OPX file.
	for _, name := range names {
		source, target := filepath.Join(stage, name), filepath.Join(root, name)
		if err := os.Rename(source, target); err != nil {
			return err
		}
		defer func() {
			err = errors.Join(err, os.Rename(target, source))
		}()
	}
	return runOriginAppJob(origin, stage, "pack", script)
}

func runOriginAppJob(origin, stage, job, commands string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	log := filepath.Join(stage, job+".log")
	cmd := exec.CommandContext(ctx, origin)
	cmd.Dir = filepath.Dir(origin)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CmdLine: syscall.EscapeArg(origin) + ` -m -hs -slog "` + log +
			`" -rs if (@V >= 10.4 && @V < 10.5) { ` + commands + ` }; doc -s; exit;`}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("Origin %s timed out: %w", job, ctx.Err())
		}
		return fmt.Errorf("Origin %s: %w", job, err)
	}
	return nil
}

func originAppNames(root string) (map[string]bool, error) {
	names := make(map[string]bool)
	source, err := os.Open(filepath.Join(root, "OPXList.xml"))
	if os.IsNotExist(err) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	defer source.Close()
	var list struct {
		Packages []struct {
			Name string `xml:"Label,attr"`
		} `xml:"Package"`
	}
	if err := xml.NewDecoder(source).Decode(&list); err != nil {
		return nil, fmt.Errorf("read Origin App registrations: %w", err)
	}
	for _, pkg := range list.Packages {
		names[strings.ToLower(pkg.Name)] = true
	}
	return names, nil
}

func ownsApp(root, name string) bool {
	dir := filepath.Join(root, name)
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil || !strings.EqualFold(physical, dir) {
		return false
	}
	marker := filepath.Join(dir, appOwnershipFile)
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256 {
		return false
	}
	data, err := os.ReadFile(marker)
	return err == nil && strings.TrimSpace(string(data)) == name
}

func verifyRegisteredApps(root string, names [2]string) error {
	registered, err := originAppNames(root)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !registered[strings.ToLower(name)] || !ownsApp(root, name) {
			return fmt.Errorf("Origin did not register and unpack %q", name)
		}
	}
	for i, file := range []string{"start.py", "stop.vbs"} {
		info, err := os.Stat(filepath.Join(root, names[i], file))
		if err != nil || info.Size() == 0 {
			return fmt.Errorf("Origin did not install %s for %q", file, names[i])
		}
	}
	return nil
}

func removeOwnedApps(origin, root, stage string, names [2]string) error {
	registered, err := originAppNames(root)
	if err != nil {
		return err
	}
	var commands strings.Builder
	var owned []string
	for index, name := range names {
		dir := filepath.Join(root, name)
		if !registered[strings.ToLower(name)] {
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				if err != nil {
					return err
				}
				if err := removeUnregisteredApp(root, name, index == 1); err != nil {
					return err
				}
			}
			continue
		}
		if !ownsApp(root, name) {
			return fmt.Errorf("refusing to uninstall %q without its installation marker", name)
		}
		if index == 1 {
			if err := os.Remove(filepath.Join(dir, stopExecutable)); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove the installed Stop executable: %w", err)
			}
		}
		owned = append(owned, name)
		fmt.Fprintf(&commands, `mcpAppName$ = "%s"; mcpRemoveStatus = origin_mcp_remove_app(); `, name)
	}
	if len(owned) == 0 {
		return nil
	}
	source := filepath.Join(stage, "remove_app.c")
	if err := os.WriteFile(source, []byte(removeAppSource), 0644); err != nil {
		return err
	}
	script := fmt.Sprintf(`if (run.LoadOC("%s") == 0) { string mcpAppName$; int mcpRemoveStatus; %s }; `, source, commands.String())
	if err := runOriginAppJob(origin, stage, "uninstall", script); err != nil {
		return err
	}
	registered, err = originAppNames(root)
	if err != nil {
		return err
	}
	for _, name := range owned {
		if registered[strings.ToLower(name)] {
			return fmt.Errorf("Origin did not unregister %q", name)
		}
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			return fmt.Errorf("Origin left files under %q", filepath.Join(root, name))
		}
	}
	return nil
}

func removeUnregisteredApp(root, name string, stop bool) error {
	if !ownsApp(root, name) {
		return fmt.Errorf("refusing to clean %q without its installation marker", name)
	}
	dir := filepath.Join(root, name)
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	known := []string{"AppIcon.png", "launch.ogs", "package.ini", appOwnershipFile, "upstream-LICENSE", "upstream-NOTICE"}
	if stop {
		known = append(known, "stop.vbs", stopExecutable)
	} else {
		known = append(known, bridgeRuntimeFiles...)
	}
	for _, entry := range files {
		if !entry.Type().IsRegular() || !slices.Contains(known, entry.Name()) {
			return fmt.Errorf("unexpected App file %q", filepath.Join(dir, entry.Name()))
		}
	}
	for _, entry := range files {
		if entry.Name() != appOwnershipFile {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(filepath.Join(dir, appOwnershipFile)); err != nil {
		return err
	}
	return os.Remove(dir)
}
