package nat

import (
	"net"
	"net/netip"
	"time"
)

// PunchStrategy names the local half of a paired punching strategy.
type PunchStrategy string

const (
	PunchStrategyUnsupported PunchStrategy = "unsupported"
	PunchConeToCone          PunchStrategy = "cone_to_cone"
	PunchConeToLinear        PunchStrategy = "cone_to_linear"
	PunchLinearToCone        PunchStrategy = "linear_to_cone"
	PunchConeToRandom        PunchStrategy = "cone_to_random"
	PunchRandomToCone        PunchStrategy = "random_to_cone"
	PunchLinearToLinear      PunchStrategy = "linear_to_linear"
	PunchLinearToRandom      PunchStrategy = "linear_to_random"
	PunchRandomToLinear      PunchStrategy = "random_to_linear"
	PunchRandomToRandom      PunchStrategy = "random_to_random"
)

// PunchPlan is a bounded prediction, not an unbounded port scan. Token is left
// for the pairing layer to fill. Predict always targets the peer's mappings.
type PunchPlan struct {
	Self     NATClass
	Peer     NATClass
	Strategy PunchStrategy
	Predict  []int
	Sockets  int
	Token    []byte
	Deadline time.Time
	Interval time.Duration
	Timeout  time.Duration
}

// PlanPunch selects deterministic local parameters from both peers' classes.
// Linear predictions extrapolate the observed stride. Random allocation gets a
// bounded, best-effort window and is expected to report ErrPunchTimeout when no
// mapping intersects it.
func PlanPunch(self ClassifyResult, peerClass NATClass, peerObservedPorts []int) PunchPlan {
	plan := PunchPlan{Self: self.Class, Peer: peerClass, Strategy: PunchStrategyUnsupported}
	observed := cleanPlanPorts(peerObservedPorts)
	configure := func(strategy PunchStrategy, sockets, before, after, stride int, interval, timeout time.Duration) {
		plan.Strategy = strategy
		plan.Sockets = sockets
		plan.Interval = interval
		plan.Timeout = timeout
		plan.Deadline = time.Now().Add(timeout)
		if peerClass == NATCone {
			plan.Predict = append([]int(nil), observed...)
			return
		}
		if len(observed) == 0 {
			return
		}
		if stride <= 0 {
			stride = observedPlanStride(observed)
		}
		plan.Predict = predictedPlanPorts(observed, before, after, stride)
	}

	switch {
	case self.Class == NATCone && peerClass == NATCone:
		configure(PunchConeToCone, 1, 0, 0, 0, 50*time.Millisecond, 4*time.Second)
	case self.Class == NATCone && peerClass == NATLinearSymmetric:
		configure(PunchConeToLinear, 1, 8, 96, 0, 20*time.Millisecond, 8*time.Second)
	case self.Class == NATLinearSymmetric && peerClass == NATCone:
		configure(PunchLinearToCone, 3, 0, 0, 0, 20*time.Millisecond, 8*time.Second)
	case self.Class == NATRandomSymmetric && peerClass == NATCone:
		configure(PunchRandomToCone, 6, 0, 0, 0, 20*time.Millisecond, 10*time.Second)
	case self.Class == NATCone && peerClass == NATRandomSymmetric:
		configure(PunchConeToRandom, 1, 32, 256, 1, 15*time.Millisecond, 12*time.Second)
	case self.Class == NATLinearSymmetric && peerClass == NATLinearSymmetric:
		configure(PunchLinearToLinear, 3, 8, 160, 0, 20*time.Millisecond, 10*time.Second)
	case self.Class == NATLinearSymmetric && peerClass == NATRandomSymmetric:
		configure(PunchLinearToRandom, 6, 32, 256, 1, 15*time.Millisecond, 12*time.Second)
	case self.Class == NATRandomSymmetric && peerClass == NATLinearSymmetric:
		configure(PunchRandomToLinear, 6, 32, 256, 0, 15*time.Millisecond, 12*time.Second)
	case self.Class == NATRandomSymmetric && peerClass == NATRandomSymmetric:
		configure(PunchRandomToRandom, 8, 32, 256, 1, 15*time.Millisecond, 12*time.Second)
	}
	return plan
}

func cleanPlanPorts(ports []int) []int {
	out := make([]int, 0, len(ports))
	seen := make(map[int]struct{}, len(ports))
	for _, port := range ports {
		if port < 1024 || port > 65535 {
			continue
		}
		if _, duplicate := seen[port]; duplicate {
			continue
		}
		seen[port] = struct{}{}
		out = append(out, port)
	}
	return out
}

func observedPlanStride(observed []int) int {
	if len(observed) < 2 {
		return 1
	}
	stride := observed[1] - observed[0]
	if stride <= 0 {
		return 1
	}
	for index := 2; index < len(observed); index++ {
		if observed[index]-observed[index-1] != stride {
			return 1
		}
	}
	return stride
}

func predictedPlanPorts(observed []int, before, after, stride int) []int {
	if len(observed) == 0 {
		return nil
	}
	base := observed[len(observed)-1]
	out := make([]int, 0, before+after+len(observed)+1)
	seen := make(map[int]struct{}, before+after+len(observed)+1)
	add := func(port int) {
		if port < 1024 || port > 65535 {
			return
		}
		if _, duplicate := seen[port]; duplicate {
			return
		}
		seen[port] = struct{}{}
		out = append(out, port)
	}
	// The next linear allocation is the only candidate that lets two fresh
	// symmetric mappings converge on their first exchange. Older observations
	// and the remaining bounded window stay as fallbacks.
	if stride > 0 {
		add(base + stride)
	}
	add(base)
	for _, port := range PredictPorts(base, before, after, stride) {
		add(port)
	}
	for _, port := range observed {
		add(port)
	}
	return out
}

// Options connects a plan to Punch without changing Punch's API. Passing Conns
// keeps all probing and the subsequent fixed-tuple transport on caller sockets.
func (plan PunchPlan) Options(remoteIPs []netip.Addr, conns []net.PacketConn) PunchOptions {
	timeout := plan.Timeout
	if timeout <= 0 && !plan.Deadline.IsZero() {
		timeout = time.Until(plan.Deadline)
		if timeout <= 0 {
			timeout = time.Nanosecond
		}
	}
	return PunchOptions{
		Token:         append([]byte(nil), plan.Token...),
		Sockets:       plan.Sockets,
		RemoteIPs:     append([]netip.Addr(nil), remoteIPs...),
		Ports:         append([]int(nil), plan.Predict...),
		Interval:      plan.Interval,
		Timeout:       timeout,
		Conns:         append([]net.PacketConn(nil), conns...),
		RequireMutual: true,
	}
}
