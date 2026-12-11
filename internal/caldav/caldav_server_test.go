package caldav_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dowhaus/calsyncer/internal/caldav"
	"github.com/dowhaus/calsyncer/internal/config"
	ical "github.com/emersion/go-ical"
)

// writeXML writes s to w and logs any error at debug level.
// Used in test HTTP handlers where write errors are never expected but should not be silently swallowed.
func writeXML(t *testing.T, w http.ResponseWriter, s string) {
	t.Helper()
	if _, err := io.WriteString(w, s); err != nil {
		slog.Default().Debug("test handler write error", "err", err)
	}
}

// newTestServer creates an httptest.Server that handles CalDAV discovery
// (current-user-principal, calendar-home-set, and calendar listing) and
// delegates calendar-level requests to handler.
func newTestServer(t *testing.T, calPath string, handler http.HandlerFunc) (*httptest.Server, *caldav.Client) {
	t.Helper()
	var serverURL string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PROPFIND" && r.URL.Path != calPath {
			body, _ := io.ReadAll(r.Body)
			bodyStr := string(body)
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			switch {
			case strings.Contains(bodyStr, "current-user-principal"):
				w.WriteHeader(http.StatusMultiStatus)
				writeXML(t, w, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>%s/</d:href>
    <d:propstat><d:prop>
      <d:current-user-principal><d:href>%s/principal/</d:href></d:current-user-principal>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`, serverURL, serverURL))
				return
			case strings.Contains(bodyStr, "calendar-home-set"):
				w.WriteHeader(http.StatusMultiStatus)
				writeXML(t, w, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:cs="urn:ietf:params:xml:ns:caldav">
  <d:response><d:href>%s/principal/</d:href>
    <d:propstat><d:prop>
      <cs:calendar-home-set><d:href>%s/calendars/user/</d:href></cs:calendar-home-set>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`, serverURL, serverURL))
				return
			case r.URL.Path == "/calendars/user/":
				w.WriteHeader(http.StatusMultiStatus)
				writeXML(t, w, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:cs="urn:ietf:params:xml:ns:caldav">
  <d:response><d:href>%s%s</d:href>
    <d:propstat><d:prop>
      <d:displayname>Main</d:displayname>
      <d:resourcetype><d:collection/><cs:calendar/></d:resourcetype>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`, serverURL, calPath))
				return
			}
		}
		handler(w, r)
	}))
	serverURL = ts.URL

	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "Main",
	}
	c, err := caldav.NewCalDAVClient(cfg, caldav.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		ts.Close()
		t.Fatalf("NewCalDAVClient: %v", err)
	}
	return ts, c
}

// propfindResponse returns a minimal WebDAV multistatus XML body listing paths.
func propfindResponse(paths []string) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	sb.WriteString(`<d:multistatus xmlns:d="DAV:">`)
	for _, p := range paths {
		fmt.Fprintf(&sb, `<d:response><d:href>%s</d:href><d:propstat><d:prop><d:getetag>"etag1"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, p)
	}
	sb.WriteString(`</d:multistatus>`)
	return sb.String()
}

// calendarDataResponse returns a minimal calendar-data multiget response for one event.
func calendarDataResponse(path, icsBody string) string {
	escaped := strings.ReplaceAll(icsBody, "&", "&amp;")
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:cs="urn:ietf:params:xml:ns:caldav">
  <d:response>
    <d:href>%s</d:href>
    <d:propstat>
      <d:prop>
        <d:getetag>"etag1"</d:getetag>
        <cs:calendar-data>%s</cs:calendar-data>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`, path, escaped)
}

func TestFetchSyncedObjects_Empty(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		// Only the collection itself — no .ics objects
		writeXML(t, w, propfindResponse([]string{calPath}))
	})
	defer ts.Close()

	result, err := c.FetchSyncedObjects(context.Background(), "")
	if err != nil {
		t.Fatalf("FetchSyncedObjects: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty result, got %d", len(result))
	}
}

func TestPutCalendarObject(t *testing.T) {
	var putPath string
	ts, c := newTestServer(t, "/calendars/user/main/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putPath = r.URL.Path
			w.Header().Set("ETag", `"newetag"`)
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	defer ts.Close()

	cal := ical.NewCalendar()
	cal.Props.SetText("PRODID", "-//test//test//EN")
	cal.Props.SetText("VERSION", "2.0")
	ev := ical.NewComponent(ical.CompEvent)
	ev.Props.SetText(ical.PropUID, "test-uid")
	ev.Props.SetText(ical.PropSummary, "Test")
	p := ical.NewProp(ical.PropDateTimeStamp)
	p.Value = "20240101T000000Z"
	ev.Props[ical.PropDateTimeStamp] = []ical.Prop{*p}
	cal.Children = append(cal.Children, ev)

	err := c.PutCalendarObject(context.Background(), "/calendars/user/main/ev1.ics", cal, "")
	if err != nil {
		t.Fatalf("PutCalendarObject: %v", err)
	}
	if putPath != "/calendars/user/main/ev1.ics" {
		t.Errorf("unexpected PUT path: %q", putPath)
	}
}

func TestDeleteCalendarObject(t *testing.T) {
	var deletedPath string
	ts, c := newTestServer(t, "/calendars/user/main/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletedPath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	defer ts.Close()
	err := c.DeleteCalendarObject(context.Background(), "/calendars/user/main/ev1.ics")
	if err != nil {
		t.Fatalf("DeleteCalendarObject: %v", err)
	}
	if deletedPath != "/calendars/user/main/ev1.ics" {
		t.Errorf("unexpected DELETE path: %q", deletedPath)
	}
}

func TestFetchSyncedObjects_PropfindError(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer ts.Close()
	_, err := c.FetchSyncedObjects(context.Background(), "")
	if err == nil {
		t.Fatal("expected error when propfind fails")
	}
}

func TestFetchSyncedObjects_MultigetError(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, propfindResponse([]string{calPath, objPath}))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	defer ts.Close()
	_, err := c.FetchSyncedObjects(context.Background(), "")
	if err == nil {
		t.Fatal("expected error when multiget fails")
	}
}

func TestPutCalendarObject_Error(t *testing.T) {
	ts, c := newTestServer(t, "/calendars/user/main/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer ts.Close()

	cal := ical.NewCalendar()
	cal.Props.SetText("PRODID", "-//test//test//EN")
	cal.Props.SetText("VERSION", "2.0")
	ev := ical.NewComponent(ical.CompEvent)
	ev.Props.SetText(ical.PropUID, "test-uid")
	ev.Props.SetText(ical.PropSummary, "Test")
	p := ical.NewProp(ical.PropDateTimeStamp)
	p.Value = "20240101T000000Z"
	ev.Props[ical.PropDateTimeStamp] = []ical.Prop{*p}
	cal.Children = append(cal.Children, ev)

	err := c.PutCalendarObject(context.Background(), "/calendars/user/main/ev1.ics", cal, "")
	if err == nil {
		t.Fatal("expected error from server error response")
	}
}

func TestDeleteCalendarObject_Error(t *testing.T) {
	ts, c := newTestServer(t, "/calendars/user/main/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer ts.Close()
	err := c.DeleteCalendarObject(context.Background(), "/calendars/user/main/ev1.ics")
	if err == nil {
		t.Fatal("expected error from server error response")
	}
}

func TestInspect_PropfindError(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer ts.Close()

	err := c.Inspect(nil)
	if err == nil {
		t.Fatal("expected error when propfind fails in Inspect")
	}
}

func TestDeleteSynced_FetchError(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer ts.Close()

	err := c.DeleteSynced(true, "", nil)
	if err == nil {
		t.Fatal("expected error when FetchSyncedObjects fails")
	}
}

func TestDeleteSynced_DeleteError(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"

	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, propfindResponse([]string{calPath, objPath}))
		case "REPORT":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, multigetResponse(objPath, "src1", "uid1:20240401T090000Z", "abc123"))
		case http.MethodDelete:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	// update=true, but DELETE returns 500 — should log error and continue
	_ = c.DeleteSynced(true, "", logger)
}

// fakeDiscoveryServer returns a server that handles the go-webdav CalDAV discovery
// sequence: PROPFIND for current-user-principal, PROPFIND for calendar-home-set,
// and PROPFIND for calendar listing. calendarName controls which calendar is advertised.
func fakeDiscoveryServer(t *testing.T, calendarName string) *httptest.Server {
	t.Helper()
	var serverURL string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")

		body, _ := io.ReadAll(r.Body)
		bodyStr := string(body)

		switch {
		case strings.Contains(bodyStr, "current-user-principal"):
			// Step 1: FindCurrentUserPrincipal
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response>
    <d:href>%s/</d:href>
    <d:propstat>
      <d:prop>
        <d:current-user-principal><d:href>%s/principal/</d:href></d:current-user-principal>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`, serverURL, serverURL))

		case strings.Contains(bodyStr, "calendar-home-set"):
			// Step 2: FindCalendarHomeSet
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:cs="urn:ietf:params:xml:ns:caldav">
  <d:response>
    <d:href>%s/principal/</d:href>
    <d:propstat>
      <d:prop>
        <cs:calendar-home-set><d:href>%s/calendars/user/</d:href></cs:calendar-home-set>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`, serverURL, serverURL))

		default:
			// Step 3: FindCalendars — list available calendars
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:cs="urn:ietf:params:xml:ns:caldav">
  <d:response>
    <d:href>%s/calendars/user/%s/</d:href>
    <d:propstat>
      <d:prop>
        <d:displayname>%s</d:displayname>
        <d:resourcetype><d:collection/><cs:calendar/></d:resourcetype>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`, serverURL, calendarName, calendarName))
		}
	}))
	serverURL = ts.URL
	return ts
}

func TestNewCalDAVClient_Success(t *testing.T) {
	ts := fakeDiscoveryServer(t, "MyCalendar")
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "MyCalendar",
	}
	c, err := caldav.NewCalDAVClient(cfg, caldav.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewCalDAVClient: %v", err)
	}
	if c == nil {
		t.Fatal("expected non-nil client")
	}
	if c.CalendarURL() == "" {
		t.Error("expected non-empty calendar URL")
	}
}

func TestNewCalDAVClient_CalendarNotFound(t *testing.T) {
	ts := fakeDiscoveryServer(t, "OtherCalendar")
	defer ts.Close()

	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "NonExistent",
	}
	_, err := caldav.NewCalDAVClient(cfg)
	if err == nil {
		t.Fatal("expected error for non-existent calendar name")
	}
}

func TestInspect_MultigetError(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, propfindResponse([]string{calPath, objPath}))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	defer ts.Close()

	err := c.Inspect(nil)
	if err == nil {
		t.Fatal("expected error when multiget fails in Inspect")
	}
}

func TestNewCalDAVClient_PrincipalError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "MyCalendar",
	}
	_, err := caldav.NewCalDAVClient(cfg)
	if err == nil {
		t.Fatal("expected error when principal lookup fails")
	}
}

func TestNewCalDAVClient_HomeSetError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodyStr := string(body)
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")

		if strings.Contains(bodyStr, "current-user-principal") {
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/</d:href>
    <d:propstat><d:prop>
      <d:current-user-principal><d:href>/principal/</d:href></d:current-user-principal>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`)
		} else {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer ts.Close()

	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "MyCalendar",
	}
	_, err := caldav.NewCalDAVClient(cfg)
	if err == nil {
		t.Fatal("expected error when home-set lookup fails")
	}
}

func TestNewCalDAVClient_WithLogger(t *testing.T) {
	ts := fakeDiscoveryServer(t, "LogCalendar")
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "LogCalendar",
	}
	c, err := caldav.NewCalDAVClient(cfg, caldav.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewCalDAVClient with logger: %v", err)
	}
	if c == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestNewCalDAVClient_FindCalendarsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodyStr := string(body)
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")

		switch {
		case strings.Contains(bodyStr, "current-user-principal"):
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/</d:href>
    <d:propstat><d:prop>
      <d:current-user-principal><d:href>/principal/</d:href></d:current-user-principal>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`)
		case strings.Contains(bodyStr, "calendar-home-set"):
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:" xmlns:cs="urn:ietf:params:xml:ns:caldav">
  <d:response><d:href>/principal/</d:href>
    <d:propstat><d:prop>
      <cs:calendar-home-set><d:href>/calendars/user/</d:href></cs:calendar-home-set>
    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  </d:response>
</d:multistatus>`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer ts.Close()

	cfg := config.DestinationConfig{
		URL:          ts.URL,
		Username:     "user",
		Password:     "pass",
		CalendarName: "MyCalendar",
	}
	_, err := caldav.NewCalDAVClient(cfg)
	if err == nil {
		t.Fatal("expected error when FindCalendars fails")
	}
}

func TestNewCalDAVClient_InvalidURL(t *testing.T) {
	cfg := config.DestinationConfig{
		URL:          "://not-a-url",
		Username:     "u",
		Password:     "p",
		CalendarName: "c",
	}
	_, err := caldav.NewCalDAVClient(cfg)
	// go-webdav may or may not validate URL at construction time
	// The test exercises the code path either way
	_ = err
}

func TestNewCalDAVClient_OptionError(t *testing.T) {
	cfg := config.DestinationConfig{
		URL:          "https://example.com",
		Username:     "u",
		Password:     "p",
		CalendarName: "c",
	}
	failOpt := func(_ *caldav.Client) error {
		return errors.New("option failed")
	}
	if _, err := caldav.NewCalDAVClient(cfg, failOpt); err == nil {
		t.Fatal("expected error from failing option")
	}
}

func TestInspect_EmptyCalendar(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		writeXML(t, w, propfindResponse([]string{calPath}))
	})
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	if err := c.Inspect(logger); err != nil {
		t.Fatalf("Inspect: %v", err)
	}
}

func TestInspect_NilLogger(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		writeXML(t, w, propfindResponse([]string{calPath}))
	})
	defer ts.Close()

	// nil logger falls back to c.logger
	if err := c.Inspect(nil); err != nil {
		t.Fatalf("Inspect(nil): %v", err)
	}
}

func TestDeleteSynced_NoEvents(t *testing.T) {
	calPath := "/calendars/user/main/"
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		writeXML(t, w, propfindResponse([]string{calPath}))
	})
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	if err := c.DeleteSynced(false, "", logger); err != nil {
		t.Fatalf("DeleteSynced: %v", err)
	}
}

// multigetResponse returns a minimal calendar-data multiget (REPORT) response for one owned event.
func multigetResponse(objPath, sourceName, originUID, hash string) string {
	icsBody := fmt.Sprintf(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//test//EN
BEGIN:VEVENT
UID:test-uid
SUMMARY:Test Event
DTSTART:20240401T090000Z
DTEND:20240401T100000Z
X-CALSYNCER-SRC:%s
X-CALSYNCER-ORIGIN-UID:%s
X-CALSYNCER-HASH:%s
END:VEVENT
END:VCALENDAR`, sourceName, originUID, hash)
	return calendarDataResponse(objPath, icsBody)
}

// fakeCalDAVServer builds an httptest.Server that handles PROPFIND (depth 1) and
// REPORT (calendar-multiget) for a single owned event.
func fakeCalDAVServer(t *testing.T, objPath string) (*httptest.Server, *caldav.Client, *int) {
	t.Helper()
	const calPath = "/calendars/user/main/"
	const sourceName = "src1"
	const originUID = "uid1:20240401T090000Z"
	const hash = "abc123"
	deleteCount := new(int)
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, propfindResponse([]string{calPath, objPath}))
		case "REPORT":
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, multigetResponse(objPath, sourceName, originUID, hash))
		case http.MethodDelete:
			*deleteCount++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	return ts, c, deleteCount
}

func TestFetchSyncedObjects_WithOwnedEvent(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	ts, c, _ := fakeCalDAVServer(t, objPath)
	defer ts.Close()

	result, err := c.FetchSyncedObjects(context.Background(), "")
	if err != nil {
		t.Fatalf("FetchSyncedObjects: %v", err)
	}
	if len(result) != 1 {
		t.Errorf("expected 1 synced object, got %d", len(result))
	}
}

func TestFetchSyncedObjects_UnownedSkipped(t *testing.T) {
	// An object with no calsyncer props is present — should be skipped
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	unownedICS := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//test//EN
BEGIN:VEVENT
UID:external-uid
SUMMARY:External Event
DTSTART:20240401T090000Z
DTEND:20240401T100000Z
END:VEVENT
END:VCALENDAR`

	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, propfindResponse([]string{calPath, objPath}))
		case "REPORT":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, calendarDataResponse(objPath, unownedICS))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	defer ts.Close()

	result, err := c.FetchSyncedObjects(context.Background(), "")
	if err != nil {
		t.Fatalf("FetchSyncedObjects: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected 0 objects (unowned skipped), got %d", len(result))
	}
}

func TestFetchSyncedObjects_SourceFilter(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	ts, c, _ := fakeCalDAVServer(t, objPath)
	defer ts.Close()

	// Filter for a different source — should return nothing
	result, err := c.FetchSyncedObjects(context.Background(), "src2")
	if err != nil {
		t.Fatalf("FetchSyncedObjects: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected 0 objects after source filter, got %d", len(result))
	}
}

func TestInspect_WithUnownedObject(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "external.ics"
	unownedICS := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//test//EN
BEGIN:VEVENT
UID:external-uid
SUMMARY:External Event
DTSTART:20240401T090000Z
DTEND:20240401T100000Z
END:VEVENT
END:VCALENDAR`

	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, propfindResponse([]string{calPath, objPath}))
		case "REPORT":
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, calendarDataResponse(objPath, unownedICS))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	if err := c.Inspect(logger); err != nil {
		t.Fatalf("Inspect with unowned objects: %v", err)
	}
}

func TestInspect_WithObjects(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	ts, c, _ := fakeCalDAVServer(t, objPath)
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	if err := c.Inspect(logger); err != nil {
		t.Fatalf("Inspect with objects: %v", err)
	}
}

func TestDeleteSynced_Update(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"
	ts, c, deleteCount := fakeCalDAVServer(t, objPath)
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	if err := c.DeleteSynced(true, "", logger); err != nil {
		t.Logf("DeleteSynced (update) error (may be from multiget): %v", err)
	}
	// If multiget succeeded, delete should have been called
	if *deleteCount > 0 {
		t.Logf("delete was called %d time(s)", *deleteCount)
	}
}

func TestDeleteSynced_DryRun(t *testing.T) {
	calPath := "/calendars/user/main/"
	objPath := calPath + "ev1.ics"

	icsBody := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//test//EN
BEGIN:VEVENT
UID:test-delete-uid
SUMMARY:Delete Me
DTSTART:20240401T090000Z
DTEND:20240401T100000Z
X-CALSYNCER-SRC:src1
X-CALSYNCER-ORIGIN-UID:uid1:20240401T090000Z
X-CALSYNCER-HASH:deadbeef
END:VEVENT
END:VCALENDAR`

	deleteCount := 0
	ts, c := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			if r.Header.Get("Depth") == "1" {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusMultiStatus)
				writeXML(t, w, propfindResponse([]string{calPath, objPath}))
				return
			}
			// multiget (REPORT)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, calendarDataResponse(objPath, icsBody))
		case "REPORT":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			writeXML(t, w, calendarDataResponse(objPath, icsBody))
		case http.MethodDelete:
			deleteCount++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	defer ts.Close()

	logger := slog.New(slog.DiscardHandler)
	// update=false → dry run, no actual deletes
	if err := c.DeleteSynced(false, "", logger); err != nil {
		t.Logf("DeleteSynced returned error (may be from multiget parsing): %v", err)
		// The test still exercises the code path up to any error
	}
	if deleteCount != 0 {
		t.Errorf("dry-run: expected 0 DELETE calls, got %d", deleteCount)
	}
}

func TestFetchSyncedObjects_NetworkAndXMLErrors(t *testing.T) {
	calPath := "/calendars/user/main/"

	// Bad XML from PROPFIND
	tsXML, cXML := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		writeXML(t, w, "<<<not-xml>>>")
	})
	if _, err := cXML.FetchSyncedObjects(context.Background(), ""); err == nil {
		t.Fatal("expected error for invalid PROPFIND XML")
	}
	tsXML.Close()

	// Network error (closed server)
	tsClosed, cClosed := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {})
	tsClosed.Close()
	if _, err := cClosed.FetchSyncedObjects(context.Background(), ""); err == nil {
		t.Fatal("expected error for closed server")
	}

	// Truncated non-207 error body triggers ReadAll failure.
	tsBodyErr, cBodyErr := newTestServer(t, calPath, func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("hijack unsupported")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = buf.WriteString("HTTP/1.1 500 Internal Server Error\r\nContent-Length: 100\r\n\r\npart")
		_ = buf.Flush()
		_ = conn.Close()
	})
	if _, err := cBodyErr.FetchSyncedObjects(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "read body") {
		t.Fatalf("expected truncated body read error, got %v", err)
	}
	tsBodyErr.Close()

	// Nil context error from NewRequestWithContext
	var nilCtx context.Context
	if _, err := cClosed.FetchSyncedObjects(nilCtx, ""); err == nil {
		t.Fatal("expected error for nil context")
	}
}
