package eval

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const scoringVersion = "010.2"

type Budget struct {
	Seconds  int `json:"seconds"`
	Requests int `json:"requests"`
	Tools    int `json:"tools"`
}

func Limits() Budget {
	return Budget{int(sessionTimeout / time.Second), maxRequests, maxToolCalls}
}

type TimedPair struct {
	Pair
	ChainID int       `json:"chainId"`
	Source  string    `json:"source"`
	Base    time.Time `json:"base"`
}

type Manifest struct {
	RunID          string      `json:"runId"`
	Started        time.Time   `json:"started"`
	Mode           string      `json:"mode"`
	CaseID         int         `json:"caseId"`
	Service        string      `json:"service"`
	Model          string      `json:"model"`
	Stream         bool        `json:"stream"`
	ToolChoice     string      `json:"tool_choice"`
	SampleVersion  string      `json:"sampleVersion"`
	ScoringVersion string      `json:"scoringVersion"`
	Limits         Budget      `json:"limits"`
	Pairs          []TimedPair `json:"pairs"`
}

func mode(id int, pilot bool) string {
	if pilot {
		return "pilot"
	}
	if id != 0 {
		return "rerun"
	}
	return "full"
}

func saveJSON(dir, file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return save(dir, file, append(b, '\n'))
}

// Keep the last complete manifest and record files readable if interrupted.
func save(dir, file string, data []byte) error {
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, file))
}

func execute(ctx context.Context, c Case, base time.Time, group string, model Chat) Record {
	setup := Record{ChainID: c.ChainID, Status: "setup_error"}
	s, err := NewSnapshot(c, base)
	if err != nil {
		setup.Status = "missing_data"
		return setup
	}
	tools := Common(s)
	if group == "B" {
		var closeMCP func()
		tools, closeMCP, err = WithMCP(ctx, s, tools)
		if err != nil {
			if errors.Is(err, ErrMissing) {
				setup.Status = "missing_data"
			}
			return setup
		}
		defer closeMCP()
	}
	input, err := json.Marshal(c)
	if err != nil {
		return setup
	}
	return Run(ctx, model, input, tools)
}

// Evaluate creates a new directory for every pilot, full run and rerun.
// Persist a record immediately after each execution, before its peer starts.
func Evaluate(ctx context.Context, root, service string, model Chat, id int, pilot bool) (string, Report, error) {
	pairs, err := SelectPairs(id, pilot)
	if err != nil {
		return "", Report{}, err
	}
	cases, err := LoadCases()
	if err != nil {
		return "", Report{}, err
	}
	now := time.Now().UTC()
	m := Manifest{Started: now, Mode: mode(id, pilot), CaseID: id, Service: service, Model: model.Model, ToolChoice: "required",
		SampleVersion: cases[0].Version, ScoringVersion: scoringVersion, Limits: Limits()}
	m.RunID = now.Format("20060102T150405.000000000Z") + "-" + m.Mode + "-" + rand.Text()
	for _, p := range pairs {
		c := cases[p.ID-1]
		var data struct{ Source string }
		if json.Unmarshal(c.Upstream, &data) != nil {
			return "", Report{}, ErrMissing
		}
		m.Pairs = append(m.Pairs, TimedPair{Pair: p, ChainID: c.ChainID, Source: data.Source})
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", Report{}, err
	}
	dir := filepath.Join(root, m.RunID)
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", Report{}, err
	}
	var records []Record
	for i, p := range pairs {
		if i != 0 && ctx.Err() != nil {
			break
		}
		base := time.Now().UTC()
		m.Pairs[i].Base = base
		if err := saveJSON(dir, "manifest.json", m); err != nil {
			return dir, Report{}, err
		}
		for _, group := range []string{p.First, p.Second} {
			if ctx.Err() != nil {
				break
			}
			r := execute(ctx, cases[p.ID-1].Clone(), base, group, model)
			r.ID, r.Round, r.Group = p.ID, p.Round, group
			if err := saveJSON(dir, recordName(p.ID, p.Round, group), r); err != nil {
				return dir, Report{}, err
			}
			records = append(records, r)
		}
	}
	report, err := writeReport(dir, "report", m, cases, pairs, records)
	if err == nil {
		err = ctx.Err()
	}
	return dir, report, err
}

func writeReport(dir, name string, m Manifest, cases []Case, pairs []Pair, records []Record) (Report, error) {
	report, err := BuildReport(cases, pairs, records)
	if err != nil {
		return Report{}, err
	}
	report.RunID, report.Mode = m.RunID, m.Mode
	if err := saveJSON(dir, name+".json", report); err != nil {
		return Report{}, err
	}
	return report, save(dir, name+".md", []byte(report.Markdown()))
}

// IDs double as directory names and arguments in reproduction commands.
var runIDPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`)

func readManifest(root, id string) (Manifest, error) {
	var m Manifest
	if !filepath.IsLocal(id) || !runIDPattern.MatchString(id) {
		return m, errors.New("无效的运行编号")
	}
	raw, err := os.ReadFile(filepath.Join(root, id, "manifest.json"))
	if err != nil {
		return m, err
	}
	if decodeRecord(raw, &m) != nil || m.RunID != id || m.Started.IsZero() {
		return m, errors.New("无效的运行清单")
	}
	return m, nil
}

func latestFull(root string) (Manifest, error) {
	var latest Manifest
	dirs, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return latest, err
	}
	for _, d := range dirs {
		if !d.IsDir() || !runIDPattern.MatchString(d.Name()) {
			continue
		}
		m, err := readManifest(root, d.Name())
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return latest, err
		}
		if m.Mode == "full" && m.Started.After(latest.Started) {
			latest = m
		}
	}
	if latest.RunID == "" {
		return latest, errors.New("没有全量正式运行记录")
	}
	return latest, nil
}

// Rescore has no model client or configuration dependency. An empty ID
// selects the newest formal run, never a pilot or single-case rerun.
func Rescore(root, id string) (string, Report, error) {
	var m Manifest
	var err error
	if id == "" {
		m, err = latestFull(root)
	} else {
		m, err = readManifest(root, id)
	}
	if err != nil {
		return "", Report{}, err
	}
	cases, err := LoadCases()
	if err != nil {
		return "", Report{}, err
	}
	if m.ScoringVersion != scoringVersion || m.SampleVersion != cases[0].Version {
		return "", Report{}, errors.New("样本或评分版本不匹配，请使用原运行版本")
	}
	pilot := m.Mode == "pilot"
	pairs, err := SelectPairs(m.CaseID, pilot)
	if err != nil || mode(m.CaseID, pilot) != m.Mode || len(pairs) != len(m.Pairs) {
		return "", Report{}, errors.New("运行清单与配对计划不符")
	}
	dir := filepath.Join(root, m.RunID)
	var records []Record
	for i, p := range pairs {
		if m.Pairs[i].Pair != p || m.Pairs[i].ChainID != cases[p.ID-1].ChainID {
			return "", Report{}, errors.New("配对或网络不匹配")
		}
		for _, group := range []string{p.First, p.Second} {
			name := recordName(p.ID, p.Round, group)
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", Report{}, err
			}
			var r Record
			if decodeRecord(raw, &r) != nil || r.ID != p.ID || r.Round != p.Round || r.Group != group || m.Pairs[i].Base.IsZero() {
				return "", Report{}, fmt.Errorf("执行记录与清单不符 %s", name)
			}
			records = append(records, r)
		}
	}
	name := "rescore-" + rand.Text()
	report, err := writeReport(dir, name, m, cases, pairs, records)
	return filepath.Join(dir, name+".md"), report, err
}
