package stand

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Find looks for an installed browser.
func Find(want string) (string, error) {
	if want != "" {
		p, err := exec.LookPath(want)
		if err != nil {
			return "", fmt.Errorf("no browser at %s", want)
		}
		return p, nil
	}
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"}
	if runtime.GOOS == "darwin" {
		names = append([]string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}, names...)
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no Chrome or Chromium was found; install one, or name it with -chrome")
}

// Release asks the browser for its version.
func Release(path string) string {
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := exec.CommandContext(c, path, "--version").Output()
	if err != nil {
		return "unknown"
	}
	f := strings.Fields(string(b))
	for i := len(f) - 1; i >= 0; i-- {
		if f[i] != "" && f[i][0] >= '0' && f[i][0] <= '9' {
			return f[i]
		}
	}
	return "unknown"
}

type chrome struct {
	cmd  *exec.Cmd
	in   *os.File
	out  *os.File
	mu   sync.Mutex
	gone chan struct{}
}

type setup struct {
	path, dir, proxy, agent, language, zone string
	width, height                           int
	noSandbox                               bool
}

func (o setup) args() []string {
	a := []string{
		"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + filepath.Join(o.dir, "profile"),
		"--no-first-run", "--no-default-browser-check", "--enable-automation", "--mute-audio", "--hide-scrollbars", "--disable-gpu", "--disable-dev-shm-usage",
		"--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--disable-default-apps", "--disable-breakpad", "--disable-crash-reporter",
		"--disable-client-side-phishing-detection", "--disable-domain-reliability", "--metrics-recording-only", "--no-pings", "--deny-permission-prompts", "--disable-notifications",
		"--password-store=basic", "--use-mock-keychain", "--disk-cache-size=52428800", "--js-flags=--max-old-space-size=768",
		"--disable-features=MediaRouter,OptimizationHints,Translate,DnsOverHttps,AsyncDns,WebTransport,DialMediaRouteProvider,GlobalMediaControls,AutofillServerCommunication,NetworkTimeServiceQuerying,PreconnectToSearch,SafeBrowsingHashPrefixRealTimeLookups,HashPrefixRealTimeLookups",
		"--gaia-url=http://" + nowhere, "--google-apis-url=http://" + nowhere, "--google-base-url=http://" + nowhere, "--google-url=http://" + nowhere, // what Chrome wants to know for itself
		// everything the browser sends goes through the gate of the session; it cannot look up a name by itself
		"--proxy-server=http://" + o.proxy, "--proxy-bypass-list=<-loopback>", "--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
		"--disable-quic", "--webrtc-ip-handling-policy=disable_non_proxied_udp", "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--user-agent=" + o.agent, fmt.Sprintf("--window-size=%d,%d", o.width, o.height),
	}
	if o.language != "" {
		a = append(a, "--lang="+o.language, "--accept-lang="+o.language)
	}
	if o.noSandbox {
		a = append(a, "--no-sandbox")
	}
	return append(a, "about:blank")
}

// launch starts a browser with an empty profile. It is spoken to over two pipes, so no port is open for others.
func launch(o setup, got func([]byte), log io.Writer) (*chrome, error) {
	if !canRun {
		return nil, errors.New("a stand runs on Linux and macOS")
	}
	for _, d := range []string{"profile", "t", "in", "out"} {
		if err := os.MkdirAll(filepath.Join(o.dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	r1, w1, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	r2, w2, err := os.Pipe()
	if err != nil {
		_, _ = r1.Close(), w1.Close()
		return nil, err
	}
	c := exec.Command(o.path, o.args()...)
	c.ExtraFiles = []*os.File{r1, w2}
	c.Dir = o.dir
	// the folder for temporary files is written from where the browser starts, because the path of a socket in it may not be long;
	// the browser gets a home of its own and none of the variables of this program
	c.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + o.dir, "TMPDIR=t", "XDG_CONFIG_HOME=" + filepath.Join(o.dir, "profile"), "XDG_CACHE_HOME=" + filepath.Join(o.dir, "t"), "LANG=C.UTF-8"}
	if o.zone != "" {
		c.Env = append(c.Env, "TZ="+o.zone)
	}
	c.Stderr = log
	c.WaitDelay = 2 * time.Second
	group(c)
	err = c.Start()
	_, _ = r1.Close(), w2.Close()
	if err != nil {
		_, _ = w1.Close(), r2.Close()
		return nil, err
	}
	ch := &chrome{cmd: c, in: w1, out: r2, gone: make(chan struct{})}
	go func() {
		rd := bufio.NewReaderSize(r2, 64<<10)
		for {
			b, err := rd.ReadBytes(0)
			if err != nil {
				break
			}
			got(b[:len(b)-1])
		}
		_ = c.Wait()
		endGroup(c.Process.Pid) // parts that outlived the main process
		_, _ = w1.Close(), r2.Close()
		close(ch.gone)
	}()
	return ch, nil
}

func (c *chrome) write(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.in.SetWriteDeadline(time.Now().Add(20 * time.Second)) // a browser that no longer reads
	_, err := c.in.Write(append(b, 0))
	return err
}

// end closes the browser and waits until every part of it is gone.
func (c *chrome) end() {
	endGroup(c.cmd.Process.Pid)
	select {
	case <-c.gone:
	case <-time.After(10 * time.Second):
		_ = c.out.Close()
	}
	// the first process is gone, and its helpers follow a moment later when the machine is busy
	for range 100 {
		if len(members(c.cmd.Process.Pid)) == 0 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
}
