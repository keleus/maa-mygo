package daily

import (
	"cmp"
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// Student's t critical values (two-sided 95%), 4 through 30 degrees of freedom.
var studentT95 = [...]float64{
	2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228, 2.201, 2.179, 2.160, 2.145, 2.131,
	2.120, 2.110, 2.101, 2.093, 2.086, 2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052,
	2.048, 2.045, 2.042,
}

type samples struct {
	count       uint64
	times       uint64
	sanity      uint64
	missingCost bool
	records     uint64
	sumTT       float64
	sumCC       float64
	sumTC       float64
}

func (s *samples) add(row Session, item string) {
	n := row.Drops[item]
	s.records++
	s.times += uint64(row.Times)
	s.count += uint64(n)
	s.sanity += uint64(row.Sanity)
	if row.Sanity == 0 {
		s.missingCost = true
	}
	t := float64(row.Times)
	c := float64(n)
	s.sumTT += t * t
	s.sumCC += c * c
	s.sumTC += t * c
}

func (s samples) cost(stage string) (StageCost, bool) {
	if s.count == 0 || s.sanity == 0 || s.times == 0 {
		return StageCost{}, false
	}
	var relErr float64
	if s.records < 5 {
		m := s.times
		if s.count < m {
			m = s.count
		}
		relErr = 1.96 / math.Sqrt(float64(m))
	} else {
		factor := 1.96
		if idx := int(s.records - 5); idx < len(studentT95) {
			factor = studentT95[idx]
		}
		rate := float64(s.count) / float64(s.times)
		residual := s.sumCC - 2*rate*s.sumTC + rate*rate*s.sumTT
		if residual < 0 {
			residual = 0
		}
		k := float64(s.records)
		relErr = factor * math.Sqrt(residual*k/(k-1)) / float64(s.count)
	}
	return StageCost{
		Stage:         stage,
		Count:         s.count,
		Times:         s.times,
		PerItem:       float64(s.sanity) / float64(s.count),
		RelativeError: relErr,
		MissingCost:   s.missingCost,
	}, true
}

// StageCost summarizes historical sanity cost per dropped item on one stage.
type StageCost struct {
	Stage         string
	Count         uint64
	Times         uint64
	PerItem       float64
	RelativeError float64
	MissingCost   bool
}

// Reliable reports whether the sample size and 95% confidence interval are sufficient.
func (c StageCost) Reliable() bool {
	return !c.MissingCost && c.Count >= 10 && c.RelativeError <= 0.3
}

// Ranking compares stages by historical sanity cost for a single drop item.
type Ranking struct {
	Start   string
	Rows    []StageCost
	Skipped int
}

// LoadRanking computes the historical per-item sanity cost ranking up to today (YYYY-MM-DD).
func LoadRanking(home, profileID, item, today string) (*Ranking, error) {
	if _, err := parseDate(today); err != nil {
		return nil, err
	}
	dir, exists, err := existingDailyDir(home, profileID)
	if err != nil {
		return nil, err
	}
	rank := &Ranking{}
	if !exists {
		return rank, nil
	}
	dates, err := listDates(home, profileID, minDate, today)
	if err != nil {
		return nil, err
	}
	stages := make(map[string]*samples)
	for _, date := range dates {
		day, readErr := readDayFile(filepath.Join(dir, date+".json"))
		if readErr != nil {
			rank.Skipped++
			continue
		}
		for _, session := range day.Sessions {
			trimmed := strings.TrimSpace(session.Stage)
			if session.Times == 0 || trimmed == "" || trimmed == "_INVALID_" {
				continue
			}
			if rank.Start == "" {
				rank.Start = date
			}
			st := stages[session.Stage]
			if st == nil {
				st = &samples{}
				stages[session.Stage] = st
			}
			st.add(session, item)
		}
	}
	stageNames := make([]string, 0, len(stages))
	for name := range stages {
		stageNames = append(stageNames, name)
	}
	sort.Strings(stageNames)
	for _, stage := range stageNames {
		if row, ok := stages[stage].cost(stage); ok {
			rank.Rows = append(rank.Rows, row)
		}
	}
	sort.SliceStable(rank.Rows, func(i, j int) bool {
		a, b := rank.Rows[i], rank.Rows[j]
		ar, br := a.Reliable(), b.Reliable()
		if ar != br {
			return ar
		}
		if a.MissingCost != b.MissingCost {
			return !a.MissingCost
		}
		if c := cmp.Compare(a.PerItem, b.PerItem); c != 0 {
			return c < 0
		}
		return a.Stage < b.Stage
	})
	return rank, nil
}
