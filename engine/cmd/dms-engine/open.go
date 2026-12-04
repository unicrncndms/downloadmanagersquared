package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"downloadmanagersquared/engine/internal/engine"
	"downloadmanagersquared/engine/internal/ipc"
	"downloadmanagersquared/engine/internal/winutil"
)

var errOpenItem = errors.New("choose one .torrent file on a drive or one magnet link")

func openRequest(args []string) (engine.AddRequest, error) {
	// The association command has a fixed --open prefix. A malformed item
	// can't turn its arguments into installer flags.
	if len(args) == 2 && args[0] == "--open" {
		args = args[1:]
	}
	if len(args) != 1 || strings.ContainsAny(args[0], "\"\x00\r\n") {
		return engine.AddRequest{}, errOpenItem
	}
	arg := args[0]
	const magnet = "magnet:"
	if len(arg) >= len(magnet) && strings.EqualFold(arg[:len(magnet)], magnet) {
		return engine.AddRequest{URL: magnet + arg[len(magnet):]}, nil
	}
	if !strings.EqualFold(filepath.Ext(arg), ".torrent") {
		return engine.AddRequest{}, errOpenItem
	}
	p, err := filepath.Abs(arg)
	if err != nil || !winutil.LocalAbs(p) || !filepath.IsLocal(p[3:]) {
		return engine.AddRequest{}, errOpenItem
	}
	return engine.AddRequest{FilePath: p}, nil
}

func openItem(exe string, args []string) error {
	req, err := openRequest(args)
	if err != nil {
		return err
	}
	ipc.UseEngine(exe)
	c, err := connectForOpen(exe)
	if err != nil {
		return errors.New("start DMS² and try again")
	}
	params, err := json.Marshal(req)
	if err != nil {
		c.Close()
		return err
	}
	_, err = ipc.CallOn(c, "add", params)
	c.Close()
	if err != nil {
		return errors.New("check the .torrent file or magnet link and your download folder")
	}
	// The torrent waits for the user's choice of files in Downloads.
	winutil.AllowForeground()
	ipc.Call("openManager")
	return nil
}

func connectForOpen(exe string) (net.Conn, error) {
	c, err := ipc.Dial(time.Second)
	if err == nil {
		return c, nil
	}
	const wait = 10 * time.Second
	if errors.Is(err, os.ErrNotExist) && !winutil.WaitUpdate(wait) {
		if err := winutil.StartDetached(exe); err != nil {
			return nil, err
		}
	}
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		c, err = ipc.Dial(time.Second)
		if err == nil {
			return c, nil
		}
	}
	return nil, err
}
