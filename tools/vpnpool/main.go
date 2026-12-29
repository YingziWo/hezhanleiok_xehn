// Command vpnpool publishes the current VPN Gate node list as nodes.json.
//
// What this is: one same-run snapshot merged from several independent network
// vantage points. GitHub 的 Ubuntu、Windows、macOS runner 分别请求同一时刻的
// VPN Gate，再把结果按 IP+协议+端口去重后发布到 pool 分支。
//
// What this is NOT: an accumulation across runs. VPN Gate returns a subset
// that depends on the requester's source address; desktop XEHN already unions
// its direct view with a second egress view. The update workflows reproduce
// that design with different runner egresses. A relay absent from this run's
// snapshots is not carried forward from yesterday.
//
// So why does this exist at all? Reachability. The client cannot always fetch
// the API: on a network that blocks vpngate.net the direct attempt can only time
// out, and the fallbacks cost a WARP handshake or a subscription front before a
// single node is known. A CDN file needs neither, so the list arrives in a few
// hundred milliseconds — the same 99 relays, just without the tunnel.
//
// Deliberately NOT probed: whether a relay answers from a runner's network
// says nothing about whether it answers from the user's. Dropping relays on
// that basis is how a pool loses the nodes a mainland client can actually use.
// Liveness is the client's job (it has a real handshake and a 10-minute failure
// memory); the runner's job is to publish the list faithfully.
package main

import (
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// poolSnapshot is the published file format. It is byte-for-byte the shape the
// client's cache uses (vpnGateCacheFile in vpngate.go): {at, nodes}. Keeping
// them identical is what lets the client hand the downloaded file straight to
// its own cache reader instead of maintaining a second schema.
type poolSnapshot struct {
	At    time.Time `json:"at"`
	Nodes []node    `json:"nodes"`
}

// node mirrors vpnGateNode's persisted fields. Field names must match exactly;
// internal/cache_test.go in the client asserts the round-trip.
type node struct {
	HostName     string     `json:"host_name"`
	IP           string     `json:"ip"`
	Port         int        `json:"port"`
	Proto        string     `json:"proto"`
	CountryLong  string     `json:"country_long"`
	CountryShort string     `json:"country_short"`
	Score        int        `json:"score"`
	Speed        int64      `json:"speed"`
	PingMS       int        `json:"ping_ms"`
	Sessions     int        `json:"sessions"`
	Operator     string     `json:"operator"`
	Class        string     `json:"class"`
	Profile      string     `json:"profile"`
	SeenAt       *time.Time `json:"seen_at,omitempty"`
}

// apiHosts are tried in order. vpngate.net and www.vpngate.net are the same
// service; the second host is kept because a blocked or broken front-end
// sometimes answers on one and not the other.
var apiHosts = []string{
	"https://www.vpngate.net/api/iphone/",
	"https://vpngate.net/api/iphone/",
}

const (
	maxNodesPerSnapshot = 1000
	fetchTimeout        = 30 * time.Second
)

func main() {
	out := flag.String("out", "nodes.json", "output path")
	proxy := flag.String("proxy", "", "optional HTTP proxy for the API fetch, e.g. http://127.0.0.1:10808")
	mergeDir := flag.String("merge-dir", "", "merge snapshot JSON files produced by independent egress runners")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	var (
		fresh    []node
		vantages int
		err      error
	)
	if *mergeDir != "" {
		// GitHub 托管的不同操作系统 runner 具有不同出口地址。各自抓一份
		// 同一轮 API 结果后在此按协议+地址+端口合并，等价于桌面端把主出口
		// 与第二出口视角合并；绝不读取旧 pool 累积历史节点。
		fresh, vantages, err = mergeSnapshotsDir(*mergeDir)
	} else {
		var client *http.Client
		client, err = buildClient(*proxy)
		if err == nil {
			fresh, err = fetchAll(ctx, client)
			vantages = 1
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "vpnpool: %v\n", err)
		os.Exit(1)
	}
	now := time.Now().UTC()
	for i := range fresh {
		seen := now
		fresh[i].SeenAt = &seen
	}
	// Stable order so consecutive runs only differ where the list changed; an
	// unordered file would produce a new blob on every run even when nothing
	// moved, which turns the commit history into noise.
	sortNodes(fresh)

	snap := poolSnapshot{At: now, Nodes: fresh}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "vpnpool: marshal: %v\n", err)
		os.Exit(1)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "vpnpool: write: %v\n", err)
		os.Exit(1)
	}
	countries := map[string]bool{}
	for _, n := range fresh {
		countries[n.CountryShort] = true
	}
	if vantages > 1 {
		fmt.Printf("vpnpool: published %d relays across %d countries from %d vantage points (%d bytes)\n",
			len(fresh), len(countries), vantages, len(raw))
	} else {
		fmt.Printf("vpnpool: published %d relays across %d countries (%d bytes)\n",
			len(fresh), len(countries), len(raw))
	}
}

// buildClient honours -proxy. Without it the fetch uses the process proxy
// environment, which is what a GitHub runner needs (direct) and what a local run
// behind a client needs (explicit).
func buildClient(proxy string) (*http.Client, error) {
	if proxy == "" {
		return &http.Client{Timeout: fetchTimeout}, nil
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return nil, fmt.Errorf("bad -proxy: %w", err)
	}
	return &http.Client{
		Timeout:   fetchTimeout,
		Transport: &http.Transport{Proxy: http.ProxyURL(u)},
	}, nil
}

// fetchAll queries every host and unions the answers. Two hosts returning the
// same list costs nothing (the union deduplicates); one host returning a shorter
// list because its front-end is being rebuilt is exactly the case that makes the
// union worth doing.
func fetchAll(ctx context.Context, client *http.Client) ([]node, error) {
	var lists [][]node
	var lastErr error
	for _, u := range apiHosts {
		nodes, err := fetchOne(ctx, client, u)
		if err != nil {
			lastErr = err
			fmt.Fprintf(os.Stderr, "vpnpool: %s: %v\n", u, err)
			continue
		}
		fmt.Fprintf(os.Stderr, "vpnpool: %s: %d nodes\n", u, len(nodes))
		lists = append(lists, nodes)
	}
	merged := union(lists...)
	if len(merged) == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("every API host returned an empty list")
		}
		return nil, lastErr
	}
	return merged, nil
}

func fetchOne(ctx context.Context, client *http.Client, url string) ([]node, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "xehn-pool/1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	nodes := parseCSV(body)
	if len(nodes) == 0 {
		return nil, fmt.Errorf("empty list")
	}
	return nodes, nil
}

// mergeSnapshotsDir 读取 workflow 下载的各出口快照并合并。文件按字典序
// 处理，保证同一组输入得到稳定输出；空快照不参与合并，但会明确记录。
func mergeSnapshotsDir(dir string) ([]node, int, error) {
	var lists [][]node
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".json") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var snap poolSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			return fmt.Errorf("%s: invalid snapshot: %w", path, err)
		}
		if len(snap.Nodes) == 0 {
			fmt.Fprintf(os.Stderr, "vpnpool: %s: empty snapshot skipped\n", path)
			return nil
		}
		fmt.Fprintf(os.Stderr, "vpnpool: %s: %d nodes\n", path, len(snap.Nodes))
		lists = append(lists, snap.Nodes)
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	if len(lists) == 0 {
		return nil, 0, fmt.Errorf("merge dir %s contains no non-empty snapshots", dir)
	}
	return union(lists...), len(lists), nil
}

// parseCSV is the client's parser (vpngate.go: parseVPNGateCSV), kept in step
// with it. A real csv.Reader is used because CountryLong and Operator are free
// text: a comma inside them would shift every later column under SplitN and
// move a valid node into the profile field.
func parseCSV(raw []byte) []node {
	var clean strings.Builder
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "*") {
			continue
		}
		clean.WriteString(line)
		clean.WriteString("\n")
	}
	r := csv.NewReader(strings.NewReader(clean.String()))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	var out []node
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}
		if len(rec) < 15 {
			continue
		}
		if strings.HasPrefix(rec[0], "#") || strings.EqualFold(strings.TrimSpace(rec[1]), "IP") {
			continue
		}
		rawProfile := strings.TrimSpace(rec[14])
		if rawProfile == "" {
			continue
		}
		prof, err := base64.StdEncoding.DecodeString(rawProfile)
		if err != nil {
			continue
		}
		text := string(prof)
		remoteIP, port, proto, ok := readProfile(text)
		if !ok {
			continue
		}
		host := strings.TrimSpace(rec[0])
		ip := strings.TrimSpace(rec[1])
		// The config's remote is the real landing address; the CSV IP column
		// occasionally disagrees (same rule as the client and the phone app).
		if remoteIP != "" && net.ParseIP(remoteIP) != nil {
			ip = remoteIP
		}
		if ip == "" || port <= 0 {
			continue
		}
		score, _ := strconv.Atoi(strings.TrimSpace(rec[2]))
		ping, _ := strconv.Atoi(strings.TrimSpace(rec[3]))
		speed, _ := strconv.ParseInt(strings.TrimSpace(rec[4]), 10, 64)
		sessions, _ := strconv.Atoi(strings.TrimSpace(rec[7]))
		class := "residential"
		if strings.HasPrefix(strings.ToLower(host), "public-vpn") {
			class = "datacenter"
		}
		out = append(out, node{
			HostName:     host,
			IP:           ip,
			Port:         port,
			Proto:        proto,
			CountryLong:  strings.TrimSpace(rec[5]),
			CountryShort: strings.ToUpper(strings.TrimSpace(rec[6])),
			Score:        score,
			Speed:        speed,
			PingMS:       ping,
			Sessions:     sessions,
			Operator:     strings.TrimSpace(rec[12]),
			Class:        class,
			Profile:      text,
		})
		if len(out) >= maxNodesPerSnapshot {
			break
		}
	}
	return out
}

// readProfile pulls the three directives the pool needs out of an .ovpn body
// and refuses anything the client could not dial: a profile without inline
// credentials is unusable, so publishing it would only produce a node that
// fails every attempt.
func readProfile(text string) (remote string, port int, proto string, ok bool) {
	hasCA, hasCert, hasKey := false, false, false
	proto = "tcp"
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		switch {
		case strings.EqualFold(line, "<ca>"):
			hasCA = true
		case strings.EqualFold(line, "<cert>"):
			hasCert = true
		case strings.EqualFold(line, "<key>"):
			hasKey = true
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "remote":
			if len(f) >= 3 && remote == "" {
				if p, err := strconv.Atoi(f[2]); err == nil {
					remote, port = f[1], p
				}
			}
		case "proto":
			switch strings.ToLower(f[1]) {
			case "udp", "udp4", "udp6":
				proto = "udp"
			default:
				proto = "tcp"
			}
		}
	}
	if remote == "" || port <= 0 || !hasCA || !hasCert || !hasKey {
		return "", 0, "", false
	}
	return remote, port, proto, true
}

func key(n node) string {
	proto := n.Proto
	if proto == "" {
		proto = "tcp"
	}
	return n.IP + "|" + proto + "|" + strconv.Itoa(n.Port)
}

// union folds snapshots together, keyed by IP + protocol + port. Not by IP: one
// volunteer commonly serves TCP 443 and UDP 1194 at the same time, and keying
// on the address alone would throw one of the two away.
func union(lists ...[]node) []node {
	total := 0
	for _, l := range lists {
		total += len(l)
	}
	out := make([]node, 0, total)
	idx := make(map[string]int, total)
	for _, l := range lists {
		for _, n := range l {
			k := key(n)
			if i, ok := idx[k]; ok {
				out[i] = richer(out[i], n)
				continue
			}
			idx[k] = len(out)
			out = append(out, n)
		}
	}
	return out
}

// richer keeps the first copy's identity and fills in whatever it is missing.
func richer(a, b node) node {
	out := a
	if out.CountryLong == "" {
		out.CountryLong = b.CountryLong
	}
	if out.CountryShort == "" {
		out.CountryShort = b.CountryShort
	}
	if out.Operator == "" {
		out.Operator = b.Operator
	}
	if out.Profile == "" {
		out.Profile = b.Profile
	}
	if out.Class == "" {
		out.Class = b.Class
	}
	if b.Score > out.Score {
		out.Score = b.Score
	}
	if b.Speed > out.Speed {
		out.Speed = b.Speed
	}
	if out.PingMS <= 0 && b.PingMS > 0 {
		out.PingMS = b.PingMS
	}
	if b.Sessions > out.Sessions {
		out.Sessions = b.Sessions
	}
	if out.SeenAt == nil {
		out.SeenAt = b.SeenAt
	}
	return out
}

// sortNodes gives the published file a deterministic order: country, then
// address, then port. The client re-sorts for display anyway; this exists so
// two runs that saw the same relays produce the same bytes.
func sortNodes(nodes []node) {
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].CountryShort != nodes[j].CountryShort {
			return nodes[i].CountryShort < nodes[j].CountryShort
		}
		if nodes[i].IP != nodes[j].IP {
			return nodes[i].IP < nodes[j].IP
		}
		return nodes[i].Port < nodes[j].Port
	})
}
