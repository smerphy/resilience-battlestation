// Package incident works out where each important business service stands
// against its impact tolerance during an incident, and drafts notifications.
package incident

import (
	"sort"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
)

// States of a service's tolerance clock, worst first.
const (
	// StateBreached: disruption has lasted longer than the tolerance.
	StateBreached = "breached"
	// StateApproaching: at least three quarters of the tolerance is used.
	StateApproaching = "approaching"
	// StateNoTolerance: disrupted, with no approved tolerance to measure against.
	StateNoTolerance = "no_tolerance"
	// StateWithin: disrupted for less than three quarters of the tolerance.
	StateWithin = "within"
	// StateDegraded: impaired but still delivered, so the clock does not run.
	StateDegraded = "degraded"
)

// ApproachingFraction is the share of tolerance used at which a clock is
// flagged as approaching a breach.
const ApproachingFraction = 0.75

var stateRank = map[string]int{StateBreached: 0, StateApproaching: 1, StateNoTolerance: 2, StateWithin: 3, StateDegraded: 4}

// Levels of confirmed impact on a service.
const (
	LevelDisrupted = "disrupted"
	LevelDegraded  = "degraded"
)

// Impact is one confirmed period of impact on a service.
type Impact struct {
	ServiceID string
	Level     string
	Start     time.Time
	End       *time.Time
}

// Service is a service that could be affected, with its tolerance.
type Service struct {
	ID               string
	Name             string
	ToleranceSeconds *float64
	CustomerSegments []string
}

// Prediction says the map expects a service to be affected by what is failing.
type Prediction struct {
	ServiceID string
	// Down is true when the map predicts an outage and false for degradation.
	Down  bool
	Path  []analysis.PathStep
	Notes []string
}

// Clock is one service's position against its tolerance.
type Clock struct {
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	State       string `json:"state"`
	// Confirmed is true when a person has declared the impact. Otherwise the
	// row is what the map predicts, timed from the start of the incident.
	Confirmed bool `json:"confirmed"`
	// Ongoing is true while the clock is still running.
	Ongoing bool `json:"ongoing"`
	// ElapsedSeconds is the total time disrupted so far.
	ElapsedSeconds   float64  `json:"elapsed_seconds"`
	ToleranceSeconds *float64 `json:"tolerance_seconds,omitempty"`
	// RemainingSeconds is negative once the tolerance is breached.
	RemainingSeconds *float64 `json:"remaining_seconds,omitempty"`
	// BreachAt is when a running clock reaches the tolerance, or when a
	// breached one did.
	BreachAt         *time.Time `json:"breach_at,omitempty"`
	DisruptedSince   *time.Time `json:"disrupted_since,omitempty"`
	RestoredAt       *time.Time `json:"restored_at,omitempty"`
	CustomerSegments []string   `json:"customer_segments"`
	// Path and Notes explain a prediction.
	Path  []analysis.PathStep `json:"path"`
	Notes []string            `json:"notes"`
}

// Position is the tolerance position of an incident at one moment.
type Position struct {
	At     time.Time `json:"at"`
	Clocks []Clock   `json:"clocks"`
	// Worst is the worst state among confirmed clocks, or empty.
	Worst string `json:"worst,omitempty"`
	// WorstPredicted is the worst state among unconfirmed predictions.
	WorstPredicted string `json:"worst_predicted,omitempty"`
}

// Input is what a position is worked out from.
type Input struct {
	Now time.Time
	// Started and Resolved bound the incident. Predictions run between them.
	Started  time.Time
	Resolved *time.Time
	Services []Service
	Impacts  []Impact
	// Predictions come from simulating what is failing against the map.
	Predictions []Prediction
}

// Compute works out each affected service's clock. Services that are neither
// confirmed nor predicted to be affected are left out.
func Compute(in Input) Position {
	pos := Position{At: in.Now, Clocks: []Clock{}}
	byService := map[string][]Impact{}
	for _, i := range in.Impacts {
		byService[i.ServiceID] = append(byService[i.ServiceID], i)
	}
	predicted := map[string]Prediction{}
	for _, p := range in.Predictions {
		predicted[p.ServiceID] = p
	}
	end := in.Now
	if in.Resolved != nil && in.Resolved.Before(end) {
		end = *in.Resolved
	}

	for _, svc := range in.Services {
		c := Clock{
			ServiceID: svc.ID, ServiceName: svc.Name, ToleranceSeconds: svc.ToleranceSeconds,
			CustomerSegments: svc.CustomerSegments, Path: []analysis.PathStep{}, Notes: []string{},
		}
		if c.CustomerSegments == nil {
			c.CustomerSegments = []string{}
		}
		p, isPredicted := predicted[svc.ID]
		if isPredicted {
			c.Path, c.Notes = p.Path, p.Notes
		}
		impacts := byService[svc.ID]
		switch {
		case len(impacts) > 0:
			c.Confirmed = true
			confirmed(&c, impacts, in.Now)
		case isPredicted && p.Down && end.After(in.Started):
			started := in.Started
			c.DisruptedSince = &started
			c.Ongoing = in.Resolved == nil
			run(&c, []span{{in.Started, end}}, in.Now)
		case isPredicted:
			c.State = StateDegraded
			c.Ongoing = in.Resolved == nil
		default:
			continue
		}
		pos.Clocks = append(pos.Clocks, c)
		worst := &pos.WorstPredicted
		if c.Confirmed {
			worst = &pos.Worst
		}
		if *worst == "" || stateRank[c.State] < stateRank[*worst] {
			*worst = c.State
		}
	}
	sort.SliceStable(pos.Clocks, func(i, j int) bool {
		a, b := pos.Clocks[i], pos.Clocks[j]
		if a.Confirmed != b.Confirmed {
			return a.Confirmed
		}
		if stateRank[a.State] != stateRank[b.State] {
			return stateRank[a.State] < stateRank[b.State]
		}
		return a.ServiceName < b.ServiceName
	})
	return pos
}

type span struct{ start, end time.Time }

// confirmed fills a clock from declared impacts.
func confirmed(c *Clock, impacts []Impact, now time.Time) {
	sort.Slice(impacts, func(i, j int) bool { return impacts[i].Start.Before(impacts[j].Start) })
	var spans []span
	var lastEnd *time.Time
	open := false
	for _, i := range impacts {
		until := now
		if i.End != nil {
			until = *i.End
			if lastEnd == nil || i.End.After(*lastEnd) {
				lastEnd = i.End
			}
		} else {
			open = true
			c.Ongoing = i.Level == LevelDisrupted
		}
		if i.Level != LevelDisrupted {
			continue
		}
		if c.DisruptedSince == nil {
			start := i.Start
			c.DisruptedSince = &start
		}
		if until.After(i.Start) {
			spans = append(spans, span{i.Start, until})
		}
	}
	if !open {
		c.RestoredAt = lastEnd
	}
	if c.DisruptedSince == nil {
		c.State = StateDegraded
		return
	}
	run(c, spans, now)
}

// run totals the disrupted spans and sets the state against the tolerance.
func run(c *Clock, spans []span, now time.Time) {
	for _, s := range spans {
		c.ElapsedSeconds += s.end.Sub(s.start).Seconds()
	}
	if c.ToleranceSeconds == nil {
		c.State = StateNoTolerance
		return
	}
	tolerance := *c.ToleranceSeconds
	remaining := tolerance - c.ElapsedSeconds
	c.RemainingSeconds = &remaining
	switch {
	case remaining < 0:
		c.State = StateBreached
		// Walk the spans to find the moment the tolerance ran out.
		used := 0.0
		for _, s := range spans {
			length := s.end.Sub(s.start).Seconds()
			if used+length > tolerance {
				at := s.start.Add(time.Duration((tolerance - used) * float64(time.Second)))
				c.BreachAt = &at
				break
			}
			used += length
		}
	case c.Ongoing:
		at := now.Add(time.Duration(remaining * float64(time.Second)))
		c.BreachAt = &at
		fallthrough
	default:
		c.State = StateWithin
		if c.ElapsedSeconds >= ApproachingFraction*tolerance {
			c.State = StateApproaching
		}
	}
}

// AddWorkingDays returns the date n working days after from, counting Monday
// to Friday. Public holidays are not known here and count as working days.
func AddWorkingDays(from time.Time, n int) time.Time {
	d := from
	for n > 0 {
		d = d.AddDate(0, 0, 1)
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			n--
		}
	}
	return d
}
