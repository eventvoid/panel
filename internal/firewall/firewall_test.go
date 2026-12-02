package firewall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func lines(s string) []string { return strings.Split(strings.TrimSpace(s), "\n") }

func index(rules []string, want string) int {
	return slices.IndexFunc(rules, func(l string) bool { return strings.Contains(l, want) })
}

func TestReconcileSkipsUnchangedRulesAndRepairsDrift(t *testing.T) {
	const listing = "-N MODULARNOST\n-N MODULARNOST-FWD\n-N DOCKER-USER\n-A INPUT -j MODULARNOST\n-A DOCKER-USER -j MODULARNOST-FWD\n-A MODULARNOST -j DROP\n"
	current := listing
	restores := 0
	fail := false
	run := func(_ context.Context, _ string, name string, _ ...string) error {
		if name == "iptables-restore" {
			restores++
			if fail {
				return errors.New("busy")
			}
			current = listing
		}
		return nil
	}
	read := func(context.Context, string) string { return managedRules(current) }
	var state ruleState
	for _, step := range []struct {
		name string
		spec Spec
		list string
		fail bool
		want int
	}{
		{name: "initial apply", list: listing, want: 1},
		{name: "unrelated rule", list: listing + "-A OUTPUT -j ACCEPT\n", want: 1},
		{name: "missing Docker jump", list: strings.Replace(listing, "-A DOCKER-USER -j MODULARNOST-FWD\n", "", 1), want: 2},
		{name: "flushed managed chain", list: strings.Replace(listing, "-A MODULARNOST -j DROP\n", "", 1), want: 3},
		{name: "failed apply", list: listing, spec: Spec{SSH: []int{2222}}, fail: true, want: 4},
		{name: "retry", list: listing, spec: Spec{SSH: []int{2222}}, want: 5},
	} {
		t.Run(step.name, func(t *testing.T) {
			current, fail = step.list, step.fail
			ipv6Err, err := state.reconcile(t.Context(), step.spec, run, read, kernelIPv6Disabled)
			if (err != nil) != step.fail || restores != step.want {
				t.Fatalf("reconcile = %v, IPv4 restores = %d, want %d", err, restores, step.want)
			}
			if ipv6Err != nil {
				t.Fatalf("IPv6 reconcile = %v", ipv6Err)
			}
		})
	}
}

func TestReconcileReportsIPv6ApplyFailures(t *testing.T) {
	busy := errors.New("xtables lock busy")
	missingBinary := fmt.Errorf("ip6tables-restore: %w", exec.ErrNotFound)
	noIPv6 := errors.New("Address family not supported by protocol")
	noChain := errors.New("No chain/target/match by that name")
	nftNoChain := errors.New("chain `DOCKER-USER' in table `filter' does not exist")
	const forwardInsert = "ip6tables -I DOCKER-USER 1 -j MODULARNOST-FWD"
	for _, tc := range []struct {
		name                   string
		failures               map[string]error
		ipv6Disabled           bool
		wantIPv6Error, wantErr error
	}{
		{name: "both families applied"},
		{name: "IPv6 binary missing", failures: map[string]error{"ip6tables-restore": missingBinary}},
		{name: "kernel IPv6 disabled", failures: map[string]error{"ip6tables-restore": noIPv6}, ipv6Disabled: true},
		{name: "IPv6 restore failed", failures: map[string]error{"ip6tables-restore": busy}, wantIPv6Error: busy},
		{name: "IPv6 input jump failed", failures: map[string]error{
			"ip6tables -C INPUT -j MODULARNOST": busy, "ip6tables -I INPUT 1 -j MODULARNOST": busy,
		}, wantIPv6Error: busy},
		{name: "IPv6 Docker chain absent on legacy", failures: map[string]error{
			"ip6tables -C DOCKER-USER -j MODULARNOST-FWD": noChain, forwardInsert: noChain, "ip6tables -S DOCKER-USER": noChain,
		}},
		{name: "IPv6 Docker chain absent on nftables", failures: map[string]error{
			"ip6tables -C DOCKER-USER -j MODULARNOST-FWD": nftNoChain, forwardInsert: nftNoChain, "ip6tables -S DOCKER-USER": nftNoChain,
		}},
		{name: "IPv6 Docker jump insert blocked by lock", failures: map[string]error{
			"ip6tables -C DOCKER-USER -j MODULARNOST-FWD": noChain, forwardInsert: busy,
		}, wantIPv6Error: busy},
		{name: "IPv4 restore failed", failures: map[string]error{"iptables-restore": busy}, wantErr: busy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, calls := recorder(tc.failures)
			var state ruleState
			ipv6Err, err := state.reconcile(t.Context(), Spec{}, run, nil, func() bool { return tc.ipv6Disabled })
			if !errors.Is(err, tc.wantErr) || !errors.Is(ipv6Err, tc.wantIPv6Error) {
				t.Errorf("reconcile: OK = %v, IPv6 error = %v, error = %v; want %v, %v, %v", err == nil, ipv6Err, err, tc.wantErr == nil, tc.wantIPv6Error, tc.wantErr)
			}
			if tc.wantErr != nil && slices.ContainsFunc(*calls, func(c call) bool { return strings.HasPrefix(c.name, "ip6tables") }) {
				t.Error("IPv6 was attempted after an IPv4 failure")
			}
		})
	}
}

func TestExecRunPreservesMissingBinaryError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := execRun(t.Context(), "", "nonexistent-firewall-test-binary")
	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("execRun error = %v, want %v", err, exec.ErrNotFound)
	}
}

func TestRulesAreAChainThatEndsInDropAndAlwaysKeepsSSH(t *testing.T) {
	// The spec has no SSH at all, as a panel that could not read sshd would send.
	r := lines(Rules(Spec{Allow: []Port{{443, "tcp"}, {80, "tcp"}, {10050, "tcp"}}}, false))

	if r[0] != "*filter" || r[len(r)-1] != "COMMIT" || !strings.HasSuffix(r[len(r)-2], "-j DROP") {
		t.Fatalf("a chain is declared, rebuilt and ends in DROP:\n%s", strings.Join(r, "\n"))
	}
	ssh := index(r, "--dport 22 ")
	if ssh < 0 {
		t.Fatal("port 22 is allowed whatever the spec says: a host nobody can reach cannot be repaired from the panel")
	}
	// Established connections first, so that a rule change never cuts the one it runs over.
	if est, drop := index(r, "RELATED,ESTABLISHED"), index(r, "-j DROP"); est > ssh || ssh > drop {
		t.Errorf("order: established %d, ssh %d, drop %d", est, ssh, drop)
	}
	for _, port := range []string{"80", "443", "10050"} {
		if index(r, "-p tcp --dport "+port+" ") < 0 {
			t.Errorf("port %s is allowed in the spec but not in the rules", port)
		}
	}
	// With no peers, the rules omit the management and VXLAN ports (2377 and 4789).
	for _, l := range r {
		if strings.Contains(l, "2377") || strings.Contains(l, "4789") {
			t.Errorf("a swarm port with no peer: %s", l)
		}
	}
}

func TestRulesOpenTheSwarmPortsToPeersOfTheSameFamily(t *testing.T) {
	spec := Spec{SSH: []int{2222}, Peers: []string{"10.0.0.5", "2001:db8::5", "::ffff:10.0.0.6", "10.0.0.5"}}
	v4, v6 := Rules(spec, false), Rules(spec, true)

	for _, want := range []string{
		"-A MODULARNOST -s 10.0.0.5 -p tcp -m multiport --dports 2377,7946 -j ACCEPT",
		"-A MODULARNOST -s 10.0.0.5 -p udp -m multiport --dports 7946,4789 -j ACCEPT",
		"-A MODULARNOST -s 10.0.0.5 -p esp -j ACCEPT",
		"-A MODULARNOST -s 10.0.0.6 -p esp -j ACCEPT", // a v4-mapped address is the v4 address
		"--dport 2222 ",
	} {
		if !strings.Contains(v4, want) {
			t.Errorf("v4 rules lack %q", want)
		}
	}
	if strings.Contains(v4, "2001:db8") || strings.Contains(v6, "10.0.0.5") {
		t.Error("an address of one family is in the rules of the other")
	}
	if !strings.Contains(v6, "-s 2001:db8::5 ") || !strings.Contains(v6, "-p ipv6-icmp -j ACCEPT") || strings.Contains(v6, "-p icmp ") {
		t.Errorf("v6 rules:\n%s", v6)
	}
	if strings.Count(v4, "-s 10.0.0.5 -p esp") != 1 {
		t.Error("a peer given twice is one rule")
	}
}

func TestRulesAreTheSameForTheSameSpec(t *testing.T) {
	a := Spec{SSH: []int{22, 2222}, Allow: []Port{{443, "tcp"}, {80, "tcp"}}, Peers: []string{"10.0.0.2", "10.0.0.1"}}
	b := Spec{SSH: []int{2222, 22}, Allow: []Port{{80, "tcp"}, {443, "tcp"}}, Peers: []string{"10.0.0.1", "10.0.0.2"}}
	if Rules(a, false) != Rules(b, false) || a.Sig() != b.Sig() {
		t.Error("the order of a list must not change the rules: the node would reapply for nothing")
	}
	if a.Sig() == (Spec{SSH: []int{22}}).Sig() {
		t.Error("another spec, the same signature")
	}
}

func TestValidateRefusesWhatIsNotAPortOrAnAddress(t *testing.T) {
	for name, s := range map[string]Spec{
		"a port that is zero":       {SSH: []int{0}},
		"a port above the range":    {Allow: []Port{{70000, "tcp"}}},
		"a protocol that is a rule": {Allow: []Port{{80, "tcp -j ACCEPT"}}},
		"a peer that is a rule":     {Peers: []string{"1.2.3.4 -j ACCEPT"}},
		"a peer that is a name":     {Peers: []string{"example.com"}},
	} {
		if err := s.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := (Spec{SSH: []int{22}, Allow: []Port{{53, "udp"}}, Peers: []string{"10.0.0.1", "fe80::1"}}).Validate(); err != nil {
		t.Errorf("a plain spec: %v", err)
	}
}

func TestParsePorts(t *testing.T) {
	got, err := ParsePorts("10050/tcp, 53/udp 8080")
	if err != nil || !slices.Equal(got, []Port{{10050, "tcp"}, {53, "udp"}, {8080, "tcp"}}) {
		t.Fatalf("%v, %v", got, err)
	}
	for _, bad := range []string{"x", "0", "70000/tcp", "80/icmp", "80/tcp/x"} {
		if _, err := ParsePorts(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if ssh, err := ParseInts("22,2222"); err != nil || !slices.Equal(ssh, []int{22, 2222}) {
		t.Errorf("%v, %v", ssh, err)
	}
	if p, err := ParsePorts(""); err != nil || len(p) != 0 {
		t.Errorf("nothing is nothing: %v, %v", p, err)
	}
}

type call struct{ stdin, name string }

func recorder(failing map[string]error) (runner, *[]call) {
	var calls []call
	return func(_ context.Context, stdin, name string, args ...string) error {
		key := name + " " + strings.Join(args, " ")
		calls = append(calls, call{stdin, key})
		if err := failing[key]; err != nil {
			return err
		}
		return failing[name]
	}, &calls
}

func TestApplyFillsTheChainBeforeTheJumpIsInserted(t *testing.T) {
	missing := errors.New("missing jump")
	run, calls := recorder(map[string]error{
		"iptables -C INPUT -j MODULARNOST": missing, "ip6tables -C INPUT -j MODULARNOST": missing,
		"iptables -C DOCKER-USER -j MODULARNOST-FWD": missing, "ip6tables -C DOCKER-USER -j MODULARNOST-FWD": missing,
	})
	if err := apply(context.Background(), Spec{SSH: []int{22}}, run); err != nil {
		t.Fatal(err)
	}
	var seq []string
	for _, c := range *calls {
		seq = append(seq, c.name)
	}
	want := []string{
		"iptables-restore --noflush", "iptables -C INPUT -j MODULARNOST", "iptables -I INPUT 1 -j MODULARNOST",
		"iptables -C DOCKER-USER -j MODULARNOST-FWD", "iptables -I DOCKER-USER 1 -j MODULARNOST-FWD",
		"ip6tables-restore --noflush", "ip6tables -C INPUT -j MODULARNOST", "ip6tables -I INPUT 1 -j MODULARNOST",
		"ip6tables -C DOCKER-USER -j MODULARNOST-FWD", "ip6tables -I DOCKER-USER 1 -j MODULARNOST-FWD",
	}
	if !slices.Equal(seq, want) {
		t.Errorf("commands:\n%s", strings.Join(seq, "\n"))
	}
	if !strings.Contains((*calls)[0].stdin, "*filter") {
		t.Error("the rules go in on stdin")
	}
}

func TestApplyDoesNotInsertASecondJump(t *testing.T) {
	run, calls := recorder(nil) // -C succeeds: the jump is there
	if err := apply(context.Background(), Spec{}, run); err != nil {
		t.Fatal(err)
	}
	for _, c := range *calls {
		if strings.Contains(c.name, " -I ") {
			t.Errorf("a jump was inserted again: %s", c.name)
		}
	}
}

func TestApplyFailsOnIPv4AndToleratesNoIPv6(t *testing.T) {
	run, _ := recorder(map[string]error{"ip6tables-restore": exec.ErrNotFound})
	if err := apply(context.Background(), Spec{}, run); err != nil {
		t.Errorf("a kernel without IPv6 is not an error: %v", err)
	}
	run, calls := recorder(map[string]error{"iptables-restore": errors.New("failed")})
	if err := apply(context.Background(), Spec{}, run); err == nil {
		t.Error("IPv4 not applied must be an error")
	}
	for _, c := range *calls {
		if strings.Contains(c.name, "-I INPUT") {
			t.Error("a chain that did not load must not be jumped to")
		}
	}
	if err := apply(context.Background(), Spec{Peers: []string{"nope"}}, func(context.Context, string, string, ...string) error { return nil }); err == nil {
		t.Error("a spec that is not valid reached the kernel")
	}
}

func TestClearTakesTheChainAway(t *testing.T) {
	run, calls := recorder(nil)
	// -D "succeeds" forever with this runner: the loop has to be bounded.
	if err := clearWith(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if len(*calls) > 80 {
		t.Errorf("%d commands: removing the jump never ends", len(*calls))
	}
	var tail []string
	for _, c := range *calls {
		if strings.Contains(c.name, " -X ") {
			tail = append(tail, c.name)
		}
	}
	if len(tail) != 4 {
		t.Errorf("the chain is deleted for both families: %v", tail)
	}
}

func TestTokenIsStableAndKeyedByTheSecret(t *testing.T) {
	first, again := Token("a"), Token("a")
	if first != again || first == Token("b") || len(first) != 64 {
		t.Error("token")
	}
}

type firewallTransport func(*http.Request) (*http.Response, error)

func (f firewallTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFirewallRequestsUseSuppliedToken(t *testing.T) {
	const token = "dedicated-firewall-token"
	var paths []string
	c := &http.Client{Transport: firewallTransport(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		if got := r.Header.Get("X-Panel-Token"); got != token {
			t.Errorf("%s did not send the supplied token", r.URL.Path)
		}
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}
	const core = "http://panel.example"
	if _, err := fetch(t.Context(), c, core, token, "worker"); err != nil {
		t.Fatal(err)
	}
	report(t.Context(), c, core, token, Status{Node: "worker"})
	if !slices.Equal(paths, []string{"/internal/firewall", "/internal/firewall/applied"}) {
		t.Errorf("request paths = %v", paths)
	}
}

func TestPublishedPortsAreDroppedUnlessAllowed(t *testing.T) {
	rules := Rules(Spec{Allow: []Port{{80, "tcp"}, {53, "udp"}}}, false)
	fwd := rules[strings.Index(rules, ":MODULARNOST-FWD"):]
	for _, want := range []string{
		"-A MODULARNOST-FWD -i br-+ -j ACCEPT",
		"-A MODULARNOST-FWD -p udp -m conntrack --ctstate DNAT --ctorigdstport 53 -j ACCEPT",
		"-A MODULARNOST-FWD -p tcp -m conntrack --ctstate DNAT --ctorigdstport 80 -j ACCEPT",
	} {
		if !strings.Contains(fwd, want) {
			t.Errorf("missing %q in\n%s", want, fwd)
		}
	}
	if !strings.Contains(fwd, "--ctstate DNAT -j DROP\nCOMMIT") {
		t.Error("what is not allowed must be dropped last")
	}
}
