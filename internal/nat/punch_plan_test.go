package nat

import (
	"net"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

func TestPlanPunchStrategies(t *testing.T) {
	linear := ClassifyResult{Class: NATLinearSymmetric, Base: 40004, Stride: 2, Samples: 3}
	cone := ClassifyResult{Class: NATCone, Base: 45000, Samples: 3}
	random := ClassifyResult{Class: NATRandomSymmetric, Base: 46004, Samples: 3}
	tests := []struct {
		name     string
		self     ClassifyResult
		peer     NATClass
		observed []int
		strategy PunchStrategy
		sockets  int
		interval time.Duration
		timeout  time.Duration
		ports    int
		first    int
	}{
		{name: "cone-cone", self: cone, peer: NATCone, observed: []int{45000}, strategy: PunchConeToCone, sockets: 1, interval: 50 * time.Millisecond, timeout: 4 * time.Second, ports: 1, first: 45000},
		{name: "cone-linear", self: cone, peer: NATLinearSymmetric, observed: []int{40000, 40002, 40004}, strategy: PunchConeToLinear, sockets: 1, interval: 20 * time.Millisecond, timeout: 8 * time.Second, ports: 105, first: 40006},
		{name: "linear-cone", self: linear, peer: NATCone, observed: []int{45000}, strategy: PunchLinearToCone, sockets: 3, interval: 20 * time.Millisecond, timeout: 8 * time.Second, ports: 1, first: 45000},
		{name: "random-cone", self: random, peer: NATCone, observed: []int{45000}, strategy: PunchRandomToCone, sockets: 6, interval: 20 * time.Millisecond, timeout: 10 * time.Second, ports: 1, first: 45000},
		{name: "cone-random", self: cone, peer: NATRandomSymmetric, observed: []int{46000, 46003, 46004}, strategy: PunchConeToRandom, sockets: 1, interval: 15 * time.Millisecond, timeout: 12 * time.Second, ports: 289, first: 46005},
		{name: "linear-linear", self: linear, peer: NATLinearSymmetric, observed: []int{40000, 40002, 40004}, strategy: PunchLinearToLinear, sockets: 3, interval: 20 * time.Millisecond, timeout: 10 * time.Second, ports: 169, first: 40006},
		{name: "linear-random", self: linear, peer: NATRandomSymmetric, observed: []int{46000, 46003, 46004}, strategy: PunchLinearToRandom, sockets: 6, interval: 15 * time.Millisecond, timeout: 12 * time.Second, ports: 289, first: 46005},
		{name: "random-linear", self: random, peer: NATLinearSymmetric, observed: []int{40000, 40002, 40004}, strategy: PunchRandomToLinear, sockets: 6, interval: 15 * time.Millisecond, timeout: 12 * time.Second, ports: 289, first: 40006},
		{name: "random-random", self: random, peer: NATRandomSymmetric, observed: []int{46000, 46003, 46004}, strategy: PunchRandomToRandom, sockets: 8, interval: 15 * time.Millisecond, timeout: 12 * time.Second, ports: 289, first: 46005},
		{name: "unknown", self: ClassifyResult{}, peer: NATCone, observed: []int{45000}, strategy: PunchStrategyUnsupported},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := PlanPunch(test.self, test.peer, test.observed)
			if plan.Strategy != test.strategy || plan.Sockets != test.sockets || plan.Interval != test.interval || plan.Timeout != test.timeout || len(plan.Predict) != test.ports {
				t.Fatalf("plan=%+v, want strategy=%v sockets=%d interval=%v timeout=%v ports=%d", plan, test.strategy, test.sockets, test.interval, test.timeout, test.ports)
			}
			if test.ports > 0 && plan.Predict[0] != test.first {
				t.Fatalf("first prediction=%d, want %d", plan.Predict[0], test.first)
			}
			for _, port := range plan.Predict {
				if port < 1024 || port > 65535 {
					t.Fatalf("unsafe predicted port %d", port)
				}
			}
			again := PlanPunch(test.self, test.peer, test.observed)
			if !reflect.DeepEqual(plan.Predict, again.Predict) || plan.Strategy != again.Strategy || plan.Sockets != again.Sockets {
				t.Fatalf("nondeterministic plan: first=%+v second=%+v", plan, again)
			}
			if test.strategy != PunchStrategyUnsupported && !plan.Deadline.After(time.Now().Add(-time.Second)) {
				t.Fatalf("deadline=%v", plan.Deadline)
			}
		})
	}
}

func TestPunchPlanIncludesWindowAndOptions(t *testing.T) {
	plan := PlanPunch(ClassifyResult{Class: NATCone}, NATLinearSymmetric, []int{30000, 30002, 30004})
	for _, port := range []int{30004, 30006, 30004 - 8*2, 30004 + 96*2, 30000} {
		found := false
		for _, candidate := range plan.Predict {
			found = found || candidate == port
		}
		if !found {
			t.Errorf("prediction %d missing", port)
		}
	}
	plan.Token = []byte("session-token")
	remote := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	left, right := &net.UDPConn{}, &net.UDPConn{}
	options := plan.Options(remote, []net.PacketConn{left, right})
	if options.Sockets != 1 || options.Interval != 20*time.Millisecond || options.Timeout != 8*time.Second || len(options.Conns) != 2 {
		t.Fatalf("options=%+v", options)
	}
	plan.Token[0] = 'X'
	remote[0] = netip.MustParseAddr("127.0.0.2")
	plan.Predict[0] = 1234
	if options.Token[0] != 's' || options.RemoteIPs[0] != netip.MustParseAddr("127.0.0.1") || options.Ports[0] == 1234 {
		t.Fatal("PunchOptions aliases plan input")
	}
	deadlinePlan := PunchPlan{Deadline: time.Now().Add(time.Second)}
	if timeout := deadlinePlan.Options(nil, nil).Timeout; timeout <= 0 || timeout > time.Second {
		t.Fatalf("deadline timeout=%v", timeout)
	}
}
