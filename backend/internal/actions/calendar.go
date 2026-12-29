package actions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/tools"
)

// CalendarID converts a run UUID into a Google Calendar API-safe opaque event ID.
func CalendarID(id string) string { return strings.ReplaceAll(id, "-", "") }

// CalendarMatch holds the matched calendar event metadata and attendees resolved for update/delete checks.
type CalendarMatch struct {
	Cal, ID, Title, Start, End, TZ, Description string
	Attendees                                   []string
	Recurring                                   bool
}

// CalendarBusyInterval represents a busy start/end window returned by Google Calendar freeBusy.
type CalendarBusyInterval struct{ Start, End time.Time }

// ResolveCalendarEvent resolves an ambiguous or unambiguous calendar target event from demo sources or Google Calendar.
func (s *Service) ResolveCalendarEvent(ctx context.Context, c core.Connection, cfg core.Settings, p tools.Action, matchTitleWithID, matchWindow bool) (CalendarMatch, error) {
	p.Title = strings.TrimSpace(p.Title)
	p.EventID = strings.TrimSpace(p.EventID)
	p.Calendar = strings.TrimSpace(p.Calendar)
	if p.Title == "" && p.EventID == "" {
		return CalendarMatch{}, errors.New("Specify the Calendar event title or ID")
	}
	var calendars []string
	if p.Calendar != "" {
		if !SelectedCalendar(c, p.Calendar) {
			return CalendarMatch{}, errors.New("Select the calendar in Connections first")
		}
		calendars = []string{p.Calendar}
	} else {
		if len(c.Config.Selected) == 0 || core.ContainsFold(c.Config.Selected, "primary") {
			calendars = append(calendars, "primary")
		}
		for _, cal := range c.Config.Selected {
			if !strings.EqualFold(cal, "primary") {
				calendars = append(calendars, cal)
			}
		}
		if len(calendars) == 0 {
			calendars = []string{"primary"}
		}
	}
	var hasStart bool
	var targetStart time.Time
	if matchWindow && p.Start != "" {
		parsed, err := time.Parse(time.RFC3339, p.Start)
		if err != nil {
			return CalendarMatch{}, errors.New("Use RFC3339 date-time with offset when specifying an event start time")
		}
		hasStart, targetStart = true, parsed
	}
	withinWindow := func(candidateStart string) bool {
		if !hasStart {
			return true
		}
		cs, err := time.Parse(time.RFC3339, candidateStart)
		if err != nil {
			return false
		}
		diff := cs.Sub(targetStart)
		return diff >= -15*time.Minute && diff <= 15*time.Minute
	}
	var matches []CalendarMatch
	if c.Provider == "demo" {
		rows, err := s.deps.DB.Query(ctx, `SELECT remote_id,title,body,coalesce(metadata->>'Calendar','primary'),coalesce(metadata->>'Start',''),coalesce(metadata->>'End',''),coalesce(metadata->>'Timezone',''),coalesce(metadata->'People','[]'::jsonb),coalesce(metadata->>'Thread',''),coalesce(jsonb_array_length(nullif(metadata->'Recurrence','null')),0)>0
 FROM sources WHERE owner=$1 AND connection=$2 AND kind='event' AND NOT suppressed`, c.Owner, c.ID)
		if err != nil {
			return CalendarMatch{}, errors.New("Could not look up demo Calendar events")
		}
		defer rows.Close()
		for rows.Next() {
			var remote, title, desc, cal, start, end, tz, thread string
			var peopleRaw []byte
			var hasRecurrence bool
			if err := rows.Scan(&remote, &title, &desc, &cal, &start, &end, &tz, &peopleRaw, &thread, &hasRecurrence); err != nil {
				return CalendarMatch{}, err
			}
			var attendees []string
			_ = json.Unmarshal(peopleRaw, &attendees)
			eventID := remote
			if prefix, after, ok := strings.Cut(remote, ":"); ok && prefix != "" {
				cal, eventID = prefix, after
			}
			if p.Calendar != "" && !strings.EqualFold(cal, p.Calendar) {
				continue
			}
			if p.EventID != "" && eventID != p.EventID && remote != p.EventID {
				continue
			}
			if (p.EventID == "" || matchTitleWithID) && p.Title != "" && !strings.EqualFold(strings.TrimSpace(title), p.Title) {
				continue
			}
			if !withinWindow(start) {
				continue
			}
			matches = append(matches, CalendarMatch{cal, eventID, title, start, end, tz, desc, attendees, hasRecurrence || strings.TrimSpace(thread) != ""})
		}
		if rows.Err() != nil {
			return CalendarMatch{}, rows.Err()
		}
	} else {
		if c.Provider != "calendar" {
			return CalendarMatch{}, errors.New("Connect Google Calendar first")
		}
		token, err := s.deps.AccessToken(ctx, c)
		if err != nil {
			return CalendarMatch{}, errors.New("Calendar authorization unavailable")
		}
		if p.EventID != "" {
			for _, cal := range calendars {
				var ev CalendarEvent
				err := s.ProviderRequest(ctx, token, "GET", CalendarBase+"/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(p.EventID), nil, &ev)
				if IsHTTP(err, http.StatusNotFound) || IsHTTP(err, http.StatusGone) {
					continue
				}
				if err != nil {
					return CalendarMatch{}, errors.New("Could not look up the Calendar event")
				}
				if ev.Status == "cancelled" || matchTitleWithID && p.Title != "" && !strings.EqualFold(strings.TrimSpace(ev.Summary), p.Title) {
					continue
				}
				start := ev.Start.DateTime
				if start == "" {
					start = ev.Start.Date
				}
				end := ev.End.DateTime
				if end == "" {
					end = ev.End.Date
				}
				tz := ev.Start.TimeZone
				if tz == "" {
					tz = cfg.Timezone
				}
				attendees := make([]string, 0, len(ev.Attendees))
				for _, att := range ev.Attendees {
					if att.Email != "" {
						attendees = append(attendees, att.Email)
					}
				}
				matches = append(matches, CalendarMatch{cal, ev.ID, ev.Summary, start, end, tz, ev.Description, attendees, len(ev.Recurrence) > 0 || strings.TrimSpace(ev.RecurringEventID) != ""})
				break
			}
		} else {
			timeMin := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
			timeMax := time.Now().AddDate(0, 0, 60).UTC().Format(time.RFC3339)
			if hasStart {
				timeMin = targetStart.Add(-15 * time.Minute).UTC().Format(time.RFC3339)
				timeMax = targetStart.Add(3 * time.Hour).UTC().Format(time.RFC3339)
			}
			for _, cal := range calendars {
				q := url.Values{
					"singleEvents": {"true"},
					"maxResults":   {"25"},
					"timeMin":      {timeMin},
					"timeMax":      {timeMax},
					"q":            {p.Title},
				}.Encode()
				var list struct{ Items []CalendarEvent }
				if err := s.ProviderRequest(ctx, token, "GET", CalendarBase+"/calendars/"+url.PathEscape(cal)+"/events?"+q, nil, &list); err != nil {
					return CalendarMatch{}, errors.New("Could not search Google Calendar events")
				}
				for _, ev := range list.Items {
					if ev.Status == "cancelled" || !strings.EqualFold(strings.TrimSpace(ev.Summary), p.Title) {
						continue
					}
					start := ev.Start.DateTime
					if start == "" {
						start = ev.Start.Date
					}
					if !withinWindow(start) {
						continue
					}
					end := ev.End.DateTime
					if end == "" {
						end = ev.End.Date
					}
					tz := ev.Start.TimeZone
					if tz == "" {
						tz = cfg.Timezone
					}
					attendees := make([]string, 0, len(ev.Attendees))
					for _, att := range ev.Attendees {
						if att.Email != "" {
							attendees = append(attendees, att.Email)
						}
					}
					matches = append(matches, CalendarMatch{cal, ev.ID, ev.Summary, start, end, tz, ev.Description, attendees, len(ev.Recurrence) > 0 || strings.TrimSpace(ev.RecurringEventID) != ""})
				}
			}
		}
	}
	if len(matches) == 0 {
		return CalendarMatch{}, errors.New("No matching active Calendar event was found")
	}
	if len(matches) > 1 {
		return CalendarMatch{}, errors.New("Multiple matching Calendar events found; specify the event start time or calendar")
	}
	return matches[0], nil
}

// ResolveCalendarDelete binds exact calendar ID, event ID, timestamps, and timezone onto a delete proposal.
func (s *Service) ResolveCalendarDelete(ctx context.Context, c core.Connection, cfg core.Settings, p tools.Action) (tools.Action, error) {
	m, err := s.ResolveCalendarEvent(ctx, c, cfg, p, true, true)
	if err != nil {
		return p, err
	}
	if m.Recurring {
		return p, errors.New("Deleting recurring Calendar events or series is not supported; remove them in Google Calendar")
	}
	p.Calendar, p.EventID, p.Title, p.Start, p.End = m.Cal, m.ID, m.Title, m.Start, m.End
	if m.TZ != "" {
		p.Timezone = m.TZ
	} else if p.Timezone == "" {
		p.Timezone = cfg.Timezone
	}
	if p.Timezone == "" {
		p.Timezone = "UTC"
	}
	return p, nil
}

// CalendarSnapshotHash returns the canonical hash of a calendar event's fields before modification.
func CalendarSnapshotHash(m CalendarMatch) string {
	att := make([]string, len(m.Attendees))
	for i, a := range m.Attendees {
		att[i] = strings.ToLower(a)
	}
	slices.Sort(att)
	raw, _ := json.Marshal(struct {
		Cal, ID, Title, Start, End, TZ, Desc string
		Att                                  []string
	}{m.Cal, m.ID, m.Title, m.Start, m.End, m.TZ, m.Description, att})
	return core.Digest(raw)
}

// ResolveCalendarUpdate resolves the existing event snapshot, binds Expected hash, and merges requested updates.
func (s *Service) ResolveCalendarUpdate(ctx context.Context, c core.Connection, cfg core.Settings, p tools.Action, duration time.Duration) (tools.Action, error) {
	m, err := s.ResolveCalendarEvent(ctx, c, cfg, p, false, false)
	if err != nil {
		return p, err
	}
	p.Expected = CalendarSnapshotHash(m)
	origStart, _ := time.Parse(time.RFC3339, m.Start)
	origEnd, _ := time.Parse(time.RFC3339, m.End)
	p.Calendar, p.EventID = m.Cal, m.ID
	if strings.TrimSpace(p.Title) == "" {
		p.Title = m.Title
	}
	if p.Body == "" {
		p.Body = m.Description
	}
	if p.Attendees == nil {
		if m.Attendees != nil {
			p.Attendees = m.Attendees
		} else {
			p.Attendees = []string{}
		}
	}
	if p.Timezone == "" {
		if m.TZ != "" {
			p.Timezone = m.TZ
		} else {
			p.Timezone = cfg.Timezone
		}
	}
	if p.Timezone == "" {
		p.Timezone = "UTC"
	}
	if p.Start == "" && p.End == "" && duration > 0 && !origStart.IsZero() {
		p.Start = m.Start
		p.End = origStart.Add(duration).Format(time.RFC3339)
	} else if p.Start == "" && p.End == "" {
		p.Start, p.End = m.Start, m.End
	} else if p.Start == "" && p.End != "" {
		if duration > 0 && !origStart.IsZero() {
			p.Start = m.Start
			p.End = origStart.Add(duration).Format(time.RFC3339)
		} else {
			p.Start = m.Start
		}
	} else if p.Start != "" && p.End == "" {
		startAt, err := time.Parse(time.RFC3339, p.Start)
		if err != nil {
			return p, errors.New("Use RFC3339 date-time with offset for the updated event start")
		}
		if duration <= 0 && !origStart.IsZero() && origEnd.After(origStart) {
			duration = origEnd.Sub(origStart)
		}
		if duration <= 0 {
			duration = 30 * time.Minute
		}
		p.End = startAt.Add(duration).Format(time.RFC3339)
	}
	return p, nil
}

// CheckAvailability checks free/busy conflicts for p's requested start/end window.
func (s *Service) CheckAvailability(ctx context.Context, c core.Connection, p tools.Action) error {
	return s.CheckAvailabilityExclude(ctx, c, p, "")
}

// CheckAvailabilityExclude checks free/busy conflicts while ignoring excludeRemote when updating an existing event.
func (s *Service) CheckAvailabilityExclude(ctx context.Context, c core.Connection, p tools.Action, excludeRemote string) error {
	if c.Provider == "demo" {
		var conflict bool
		err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND connection=$2 AND kind='event' AND NOT suppressed
  AND ($5='' OR remote_id<>$5)
  AND metadata->>'Start'<>'' AND metadata->>'End'<>'' AND (metadata->>'Start')::timestamptz<$4 AND (metadata->>'End')::timestamptz>$3)`, c.Owner, c.ID, p.Start, p.End, excludeRemote).Scan(&conflict)
		if err != nil {
			return errors.New("Could not check demo availability")
		}
		if conflict {
			return core.ErrBusy
		}
		return nil
	}
	busy, err := s.CalendarFreeBusy(ctx, c, p)
	if err != nil {
		return err
	}
	if len(busy) == 0 {
		return nil
	}
	if excludeRemote == "" {
		return core.ErrBusy
	}
	cal, excludeID, _ := strings.Cut(excludeRemote, ":")
	if cal == "" {
		cal = p.Calendar
	}
	start, startErr := time.Parse(time.RFC3339, p.Start)
	end, endErr := time.Parse(time.RFC3339, p.End)
	if startErr != nil || endErr != nil {
		return core.ErrBusy
	}
	token, err := s.deps.AccessToken(ctx, c)
	if err != nil {
		return errors.New("Calendar authorization unavailable")
	}
	q := url.Values{
		"singleEvents": {"true"},
		"maxResults":   {"50"},
		"timeMin":      {p.Start},
		"timeMax":      {p.End},
	}
	for page := 0; page < 5; page++ {
		var list struct {
			Items         []CalendarEvent
			NextPageToken string
		}
		if err := s.ProviderRequest(ctx, token, "GET", CalendarBase+"/calendars/"+url.PathEscape(cal)+"/events?"+q.Encode(), nil, &list); err != nil {
			return errors.New("Could not verify calendar availability")
		}
		for _, ev := range list.Items {
			if ev.Status == "cancelled" || ev.Transparency == "transparent" || ev.ID == excludeID {
				continue
			}
			if ev.Start.Date != "" {
				return core.ErrBusy
			}
			evStart, e1 := time.Parse(time.RFC3339, ev.Start.DateTime)
			evEnd, e2 := time.Parse(time.RFC3339, ev.End.DateTime)
			if e1 != nil || e2 != nil || (evEnd.After(start) && evStart.Before(end)) {
				return core.ErrBusy
			}
		}
		if list.NextPageToken == "" {
			return nil
		}
		q.Set("pageToken", list.NextPageToken)
	}
	return errors.New("Could not verify calendar availability")
}

// CalendarFreeBusyCalendars queries Google Calendar freeBusy across the selected calendars.
func (s *Service) CalendarFreeBusyCalendars(ctx context.Context, c core.Connection, p tools.Action, calendars []string) ([]CalendarBusyInterval, error) {
	if c.Provider != "calendar" {
		return nil, errors.New("Connect Google Calendar before checking availability")
	}
	token, err := s.deps.AccessToken(ctx, c)
	if err != nil {
		return nil, errors.New("Calendar authorization unavailable")
	}
	if len(calendars) == 0 {
		calendars = []string{p.Calendar}
	}
	ids := make([]string, 0, len(calendars))
	items := make([]map[string]string, 0, len(calendars))
	seen := make(map[string]bool, len(calendars))
	for _, cal := range calendars {
		id := cal
		if id == "primary" {
			id = c.Account
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		items = append(items, map[string]string{"id": id})
	}
	var response struct {
		Calendars map[string]struct {
			Busy   []CalendarBusyInterval
			Errors []json.RawMessage
		}
	}
	payload := map[string]any{"timeMin": p.Start, "timeMax": p.End, "timeZone": p.Timezone, "items": items}
	err = s.ProviderRequest(ctx, token, "POST", CalendarBase+"/freeBusy", payload, &response)
	if err != nil {
		return nil, errors.New("Could not verify calendar availability")
	}
	var allBusy []CalendarBusyInterval
	for _, id := range ids {
		busy, ok := response.Calendars[id]
		if !ok || len(busy.Errors) > 0 {
			return nil, errors.New("Could not verify calendar availability")
		}
		for _, interval := range busy.Busy {
			if interval.Start.IsZero() || !interval.End.After(interval.Start) {
				return nil, errors.New("Could not verify calendar availability")
			}
			allBusy = append(allBusy, interval)
		}
	}
	return allBusy, nil
}

// CalendarFreeBusy queries Google Calendar freeBusy for p.Calendar.
func (s *Service) CalendarFreeBusy(ctx context.Context, c core.Connection, p tools.Action) ([]CalendarBusyInterval, error) {
	return s.CalendarFreeBusyCalendars(ctx, c, p, nil)
}

// NextProjectReviewSlot finds the first open weekday slot starting from now for duration within hours.
func (s *Service) NextProjectReviewSlot(ctx context.Context, c core.Connection, p tools.Action, now time.Time, duration time.Duration, hours *core.WeekdayHours) (tools.Action, error) {
	return s.NextWeekdayCalendarSlot(ctx, c, p, now, time.Time{}, duration, hours)
}

// NextWeekdayCalendarSlot finds an open weekday business-hours slot between now and deadline.
func (s *Service) NextWeekdayCalendarSlot(ctx context.Context, c core.Connection, p tools.Action, now, deadline time.Time, duration time.Duration, hours *core.WeekdayHours) (tools.Action, error) {
	if !SelectedCalendar(c, p.Calendar) {
		return p, errors.New("Select the calendar in Connections first")
	}
	opening, closing, ok := hours.Clocks()
	if !ok || duration > closing.Sub(opening) {
		return p, errors.New("Choose a duration that fits your weekday hours or pick a time manually")
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), opening.Hour(), opening.Minute(), 0, 0, now.Location())
	until := day.AddDate(0, 0, 7)
	if !deadline.IsZero() && deadline.Before(until) {
		until = deadline
	}
	p.Start, p.End = now.Format(time.RFC3339), until.Format(time.RFC3339)
	calendars := []string{p.Calendar}
	if len(c.Config.Selected) > 1 {
		calendars = append(calendars, c.Config.Selected...)
	}
	busy, err := s.CalendarFreeBusyCalendars(ctx, c, p, calendars)
	if err != nil {
		return p, err
	}
	slices.SortFunc(busy, func(a, b CalendarBusyInterval) int { return a.Start.Compare(b.Start) })
	earliest := now.Truncate(time.Minute).Add(time.Minute)
	for d := 0; d < 7; d++ {
		open := day.AddDate(0, 0, d)
		if open.Weekday() == time.Saturday || open.Weekday() == time.Sunday {
			continue
		}
		start := open
		if start.Before(earliest) {
			start = earliest
		}
		for _, interval := range busy {
			if !interval.Start.Before(start.Add(duration)) {
				break
			}
			if interval.End.After(start) {
				start = interval.End.In(now.Location())
			}
		}
		close := time.Date(open.Year(), open.Month(), open.Day(), closing.Hour(), closing.Minute(), 0, 0, now.Location())
		if end := start.Add(duration); !end.After(close) && (deadline.IsZero() || end.Before(deadline)) {
			p.Start, p.End = start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano)
			return p, nil
		}
	}
	return p, errors.New("No available block during weekday business hours was found in the next week. Choose a time manually.")
}
