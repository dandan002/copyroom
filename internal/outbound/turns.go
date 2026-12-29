package outbound

import (
	"slices"
	"strings"
	"sync"

	"github.com/dandan002/copyroom/internal/store"
)

const (
	// Without a relay, each email waits on its recipients' own servers, and some keep it waiting for minutes, by
	// accident or on purpose. So many are sent at once, and neither one agent nor one domain can take every worker.
	workers             = 16
	perAgent, perDomain = 4, 4
	// A relay answers at once, and may not like many connections.
	relayWorkers = 4
)

// turns is what's being sent now.
type turns struct {
	mu      sync.Mutex
	all     int
	agents  map[string]int
	domains map[string]int
}

// full are the keys with as many as they can have.
func full(counts map[string]int, most int) []string {
	out := []string{}
	for k, n := range counts {
		if n >= most {
			out = append(out, k)
		}
	}
	return out
}

// take claims the next email there's room for. done gives its room back. Claims are made one at a time, or two could
// both take the last place.
func (t *turns) take(direct bool, claim func(busyAgents, busyDomains []string) (store.Job, error)) (job store.Job, done func(), err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !direct && t.all >= relayWorkers {
		return job, nil, store.ErrNotFound
	}
	if t.agents == nil {
		t.agents, t.domains = map[string]int{}, map[string]int{}
	}
	var agents, domains []string
	if direct {
		agents, domains = full(t.agents, perAgent), full(t.domains, perDomain)
	}
	if job, err = claim(agents, domains); err != nil {
		return job, nil, err
	}
	var to []string
	for _, r := range job.Rcpts {
		if d := domainOf(r); !slices.Contains(to, d) {
			to = append(to, d)
		}
	}
	count := func(by int) {
		t.all += by
		add(t.agents, job.AgentID, by)
		for _, d := range to {
			add(t.domains, d, by)
		}
	}
	count(1)
	return job, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		count(-1)
	}, nil
}

func add(counts map[string]int, key string, by int) {
	if counts[key] += by; counts[key] == 0 {
		delete(counts, key)
	}
}

func domainOf(address string) string {
	return strings.ToLower(address[strings.LastIndex(address, "@")+1:])
}
