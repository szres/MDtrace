package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"mdtrace/internal/event"
	"mdtrace/internal/missions"
)

// geoSummary describes an event's map inputs; a zero value means the event has none.
type geoSummary struct {
	routes, coastlineWays, roadWays int
}

// roadClasses are the OpenStreetMap highway classes import-geo.py saves and charts.R draws.
var roadClasses = map[string]bool{"motorway": true, "trunk": true, "primary": true, "secondary": true}

// checkGeo validates geo/routes.json and geo/coastline.json against the mission list. Both files
// are optional together: without them the charts simply leave out the maps.
func checkGeo(ev *event.Event, list []missions.Mission) (geoSummary, error) {
	routesRaw, routesErr := os.ReadFile(ev.Path("geo", "routes.json"))
	coastRaw, coastErr := os.ReadFile(ev.Path("geo", "coastline.json"))
	if errors.Is(routesErr, os.ErrNotExist) && errors.Is(coastErr, os.ErrNotExist) {
		return geoSummary{}, nil
	}
	if routesErr != nil {
		return geoSummary{}, fmt.Errorf("geo: %w (routes.json and coastline.json go together)", routesErr)
	}
	if coastErr != nil {
		return geoSummary{}, fmt.Errorf("geo: %w (routes.json and coastline.json go together)", coastErr)
	}
	var routes struct {
		Routes []struct {
			MissionGUID string      `json:"missionGuid"`
			Points      [][]float64 `json:"points"`
		} `json:"routes"`
	}
	if err := json.Unmarshal(routesRaw, &routes); err != nil {
		return geoSummary{}, fmt.Errorf("geo/routes.json: %w", err)
	}
	byGUID := map[string]int{}
	for _, r := range routes.Routes {
		if len(r.Points) < 2 {
			return geoSummary{}, fmt.Errorf("geo/routes.json: route %s has fewer than 2 points", r.MissionGUID)
		}
		for _, p := range r.Points {
			if len(p) != 2 {
				return geoSummary{}, fmt.Errorf("geo/routes.json: route %s has a point that is not [lat, lng]", r.MissionGUID)
			}
		}
		byGUID[r.MissionGUID]++
	}
	for _, m := range list {
		if byGUID[m.GUID] != 1 {
			return geoSummary{}, fmt.Errorf("geo/routes.json: mission #%02d %s needs exactly one route, found %d", m.Order, m.DisplayName, byGUID[m.GUID])
		}
	}
	if len(routes.Routes) != len(list) {
		return geoSummary{}, fmt.Errorf("geo/routes.json has %d routes for %d missions", len(routes.Routes), len(list))
	}
	var coast struct {
		Ways [][][]float64 `json:"ways"`
	}
	if err := json.Unmarshal(coastRaw, &coast); err != nil {
		return geoSummary{}, fmt.Errorf("geo/coastline.json: %w", err)
	}
	roads, err := checkRoads(ev)
	if err != nil {
		return geoSummary{}, err
	}
	return geoSummary{routes: len(routes.Routes), coastlineWays: len(coast.Ways), roadWays: roads}, nil
}

// checkRoads validates the optional geo/roads.json and returns its number of ways.
func checkRoads(ev *event.Event) (int, error) {
	raw, err := os.ReadFile(ev.Path("geo", "roads.json"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("geo/roads.json: %w", err)
	}
	var roads struct {
		Ways []struct {
			Class  string      `json:"class"`
			Points [][]float64 `json:"points"`
		} `json:"ways"`
	}
	if err := json.Unmarshal(raw, &roads); err != nil {
		return 0, fmt.Errorf("geo/roads.json: %w", err)
	}
	for i, w := range roads.Ways {
		if !roadClasses[w.Class] {
			return 0, fmt.Errorf("geo/roads.json: way %d has unknown class %q", i, w.Class)
		}
		if len(w.Points) < 2 {
			return 0, fmt.Errorf("geo/roads.json: way %d has fewer than 2 points", i)
		}
		for _, p := range w.Points {
			if len(p) != 2 {
				return 0, fmt.Errorf("geo/roads.json: way %d has a point that is not [lat, lng]", i)
			}
		}
	}
	return len(roads.Ways), nil
}

// checkEvent validates everything an event needs and writes a short summary.
func checkEvent(w io.Writer, ev *event.Event, list []missions.Mission) error {
	orders := map[int]bool{}
	for _, m := range list {
		orders[m.Order] = true
	}
	if f := ev.MapFocus; f != nil {
		for _, order := range f.Orders {
			if !orders[order] {
				return fmt.Errorf("mapFocus.orders: no mission #%02d in missions.json", order)
			}
		}
	}
	geo, err := checkGeo(ev, list)
	if err != nil {
		return err
	}

	fmt.Fprintf(w, "event      %s · %s / %s\n", ev.Slug, ev.Name.EN, ev.Name.ZH)
	fmt.Fprintf(w, "time zone  %s\n", ev.Timezone)
	if ev.MissionDay != "" {
		fmt.Fprintf(w, "MD day     %s, 00:00–23:59 %s\n", ev.MissionDay, ev.Timezone)
	} else {
		fmt.Fprintln(w, "MD day     not set (left out of the dashboard comparison)")
	}
	fmt.Fprintf(w, "missions   %d\n", len(list))
	if wx := ev.Weather; wx != nil {
		fmt.Fprintf(w, "weather    %.4f, %.4f (%s)\n", wx.Lat, wx.Lng, wx.Area.EN)
	} else {
		fmt.Fprintln(w, "weather    off (no weather point)")
	}
	if geo.routes == 0 {
		fmt.Fprintln(w, "map        off (no geo/)")
	} else {
		focus := "no zoom panel"
		if f := ev.MapFocus; f != nil {
			labels := make([]string, len(f.Orders))
			for i, order := range f.Orders {
				labels[i] = fmt.Sprintf("#%02d", order)
			}
			focus = fmt.Sprintf("zoom on %s (%s)", f.Label.EN, strings.Join(labels, " "))
		}
		roads := "no roads"
		if geo.roadWays > 0 {
			roads = fmt.Sprintf("%d road ways", geo.roadWays)
		}
		fmt.Fprintf(w, "map        %d routes, %d coastline/river ways, %s, %s\n", geo.routes, geo.coastlineWays, roads, focus)
	}
	return nil
}

func runCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	flags := addEventFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	ev, list, err := loadEventMissions(flags)
	if err != nil {
		return err
	}
	return checkEvent(os.Stdout, ev, list)
}
