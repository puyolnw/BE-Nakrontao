// Package recommend builds a visit plan from interests and a time budget (scope 6.x).
// Rule-based + content-based, as agreed in scope: no trained model, no live traffic.
package recommend

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/httpx"
)

type Place struct {
	ID           int64             `json:"id"`
	Category     string            `json:"category"`
	Name         map[string]string `json:"name"`
	Lat          float64           `json:"lat"`
	Lon          float64           `json:"lon"`
	VisitMinutes int               `json:"visit_minutes"`
	Tags         []string          `json:"tags"`
	Images       []string          `json:"images"`
	OpenHours    map[string]string `json:"open_hours"`
}

type Request struct {
	Interests []string `json:"interests"` // categories or tags, e.g. sacred, history, food
	Minutes   int      `json:"minutes"`
	StartLat  *float64 `json:"start_lat"`
	StartLon  *float64 `json:"start_lon"`
	Mode      string   `json:"mode"` // walk | drive
}

type Stop struct {
	Place       Place    `json:"place"`
	TravelMin   int      `json:"travel_minutes"`
	ArriveAtMin int      `json:"arrive_at_minute"`
	Reasons     []string `json:"reasons"` // machine codes, translated by the client (scope 6.7)
	Score       float64  `json:"score"`
}

type Plan struct {
	Stops        []Stop `json:"stops"`
	TotalMinutes int    `json:"total_minutes"`
	// Missing lists chosen interests that no published place serves; NoTime those whose places do not
	// fit the time budget. The page tells the visitor instead of filling the plan with other places.
	Missing []string `json:"missing"`
	NoTime  []string `json:"no_time"`
}

const (
	anchorCategory = "sacred" // the main shrine is the reason people come; every plan starts there
	maxStartKm     = 30       // a start farther away means the visitor is planning from home
)

// interestTags are the place tags that also serve an interest, besides a tag of the same name.
var interestTags = map[string][]string{
	"sacred":    {"shrine"},
	"history":   {"legend", "heritage", "archaeology"},
	"culture":   {"market", "festival", "songkran"},
	"community": {"market"},
	"food":      {"market"},
}

// serves says how well a place matches one interest: 1 by category, 0.7 by tag, 0 not at all.
func serves(p Place, interest string) float64 {
	if p.Category == interest {
		return 1
	}
	for _, t := range p.Tags {
		if t == interest || slices.Contains(interestTags[interest], t) {
			return 0.7
		}
	}
	return 0
}

// Haversine distance in km.
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// travelMinutes estimates door-to-door time with a 1.3 detour factor on straight-line distance.
func travelMinutes(km float64, mode string) int {
	speed := 4.5 // km/h walking
	if mode == "drive" {
		speed = 35
	}
	return int(math.Ceil(km * 1.3 / speed * 60))
}

// Build picks places in two steps. It first gives every chosen interest a stop, then fills the time
// left; each further stop for the same interest counts less, so one large category (nine shrines)
// cannot crowd out the others. Each stop is inserted where it adds the least travel.
func Build(places []Place, req Request) Plan {
	plan := Plan{Stops: []Stop{}, Missing: []string{}, NoTime: []string{}}
	var interests []string
	for _, i := range req.Interests {
		if !slices.Contains(interests, i) {
			interests = append(interests, i)
		}
	}
	main := slices.IndexFunc(places, func(p Place) bool { return p.Category == anchorCategory })

	var route []int // indexes into places, in visiting order
	served := map[string]int{}
	used := make([]bool, len(places))
	add := func(i, at int) {
		route = slices.Insert(route, at, i)
		used[i] = true
		for _, in := range interests {
			if serves(places[i], in) > 0 {
				served[in]++
			}
		}
	}

	var start *Place
	if req.StartLat != nil && req.StartLon != nil {
		start = &Place{Lat: *req.StartLat, Lon: *req.StartLon}
		near := slices.ContainsFunc(places, func(p Place) bool {
			return Haversine(start.Lat, start.Lon, p.Lat, p.Lon) <= maxStartKm
		})
		if !near {
			start = nil
		}
	}
	leg := func(a, b Place) int { return travelMinutes(Haversine(a.Lat, a.Lon, b.Lat, b.Lon), req.Mode) }
	total := func(r []int) int {
		sum := 0
		for n, i := range r {
			if n > 0 {
				sum += leg(places[r[n-1]], places[i])
			} else if start != nil {
				sum += leg(*start, places[i])
			}
			sum += places[i].VisitMinutes
		}
		return sum
	}

	first := 0 // stops before this position stay in place
	if main >= 0 && total([]int{main}) <= req.Minutes {
		add(main, 0)
		first = 1
	}
	for {
		elapsed := total(route)
		best, bestAt, bestNew, bestVal := -1, 0, false, 0.0
		for i, p := range places {
			if used[i] {
				continue
			}
			gain, isNew := 0.0, false
			for _, in := range interests {
				if w := serves(p, in); w > 0 {
					gain += w / float64(1+served[in])
					isNew = isNew || served[in] == 0
				}
			}
			if gain == 0 || (bestNew && !isNew) {
				continue
			}
			at, extra := first, math.MaxInt
			for n := first; n <= len(route); n++ {
				d := 0
				var prev, next *Place
				if n > 0 {
					prev = &places[route[n-1]]
				} else {
					prev = start
				}
				if n < len(route) {
					next = &places[route[n]]
				}
				if prev != nil {
					d += leg(*prev, p)
				}
				if next != nil {
					d += leg(p, *next)
					if prev != nil {
						d -= leg(*prev, *next)
					}
				}
				if d < extra {
					at, extra = n, d
				}
			}
			cost := extra + p.VisitMinutes
			if elapsed+cost > req.Minutes {
				continue
			}
			// +10 minutes per stop keeps very short visits from winning on length alone.
			val := gain / float64(max(cost, 0)+10)
			if (isNew && !bestNew) || val > bestVal {
				best, bestAt, bestNew, bestVal = i, at, isNew, val
			}
		}
		if best < 0 {
			break
		}
		add(best, bestAt)
	}

	// Insertion can leave a crossing: reverse any stretch that shortens the trip.
	for improved := true; improved; {
		improved = false
		for i := first; i < len(route)-1; i++ {
			for j := i + 1; j < len(route); j++ {
				alt := slices.Clone(route)
				slices.Reverse(alt[i : j+1])
				if total(alt) < total(route) {
					route, improved = alt, true
				}
			}
		}
	}

	elapsed := 0
	for n, i := range route {
		p, travel := places[i], 0
		if n > 0 {
			travel = leg(places[route[n-1]], p)
		} else if start != nil {
			travel = leg(*start, p)
		}
		elapsed += travel
		s := Stop{Place: p, TravelMin: travel, ArriveAtMin: elapsed, Reasons: []string{}}
		if i == main {
			s.Reasons = append(s.Reasons, "key_sacred_site")
		}
		for _, in := range interests {
			w := serves(p, in)
			switch {
			case w == 1:
				s.Reasons = append(s.Reasons, "match_category:"+in)
			case w > 0:
				s.Reasons = append(s.Reasons, "match_tag:"+in)
			}
			s.Score += w
		}
		if n > 0 && travel <= 10 {
			s.Reasons = append(s.Reasons, "nearby")
		}
		plan.Stops = append(plan.Stops, s)
		elapsed += p.VisitMinutes
	}
	plan.TotalMinutes = elapsed
	for _, in := range interests {
		if served[in] > 0 {
			continue
		}
		if slices.ContainsFunc(places, func(p Place) bool { return serves(p, in) > 0 }) {
			plan.NoTime = append(plan.NoTime, in)
		} else {
			plan.Missing = append(plan.Missing, in)
		}
	}
	return plan
}

type Handler struct{ DB *pgxpool.Pool }

func (h *Handler) Plan(w http.ResponseWriter, r *http.Request) error {
	var req Request
	if err := httpx.Decode(w, r, &req); err != nil {
		return err
	}
	if req.Minutes < 15 || req.Minutes > 24*60 {
		return httpx.BadRequest("minutes must be 15-1440")
	}
	if len(req.Interests) == 0 || len(req.Interests) > 20 {
		return httpx.BadRequest("choose 1-20 interests")
	}
	if req.Mode != "drive" {
		req.Mode = "walk"
	}
	var raw []byte
	err := h.DB.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object(
		'id', id, 'category', category, 'name', name, 'lat', lat, 'lon', lon, 'visit_minutes', visit_minutes, 'tags', tags, 'images', images, 'open_hours', open_hours) ORDER BY id), '[]')
		FROM places WHERE deleted_at IS NULL AND published AND (publish_at IS NULL OR publish_at <= now())`).Scan(&raw)
	if err != nil {
		return err
	}
	var places []Place
	if err := json.Unmarshal(raw, &places); err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, Build(places, req))
}
