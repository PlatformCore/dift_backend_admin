// pkg/geo/geo.go
// Geospatial utilities — distance, bounding box, point-in-polygon.
package geo

import (
	"math"
)

const (
	EarthRadiusKm = 6371.0
	EarthRadiusM  = 6371000.0
)

// Point is a geographic coordinate.
type Point struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// HaversineDistanceKm returns the great-circle distance in kilometers
// between two lat/lng points using the Haversine formula.
func HaversineDistanceKm(a, b Point) float64 {
	lat1 := toRad(a.Lat)
	lat2 := toRad(b.Lat)
	dLat := toRad(b.Lat - a.Lat)
	dLng := toRad(b.Lng - a.Lng)

	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*
			math.Sin(dLng/2)*math.Sin(dLng/2)

	c := 2 * math.Atan2(math.Sqrt(h), math.Sqrt(1-h))
	return EarthRadiusKm * c
}

// HaversineDistanceM returns distance in meters.
func HaversineDistanceM(a, b Point) float64 {
	return HaversineDistanceKm(a, b) * 1000
}

// BoundingBox returns a bounding box around a center point with a given radius in km.
// Returns (minLat, maxLat, minLng, maxLng).
func BoundingBox(center Point, radiusKm float64) (minLat, maxLat, minLng, maxLng float64) {
	// Latitude: 1 degree ≈ 111.32 km
	latDelta := radiusKm / 111.32
	// Longitude: depends on latitude
	lngDelta := radiusKm / (111.32 * math.Cos(toRad(center.Lat)))

	minLat = center.Lat - latDelta
	maxLat = center.Lat + latDelta
	minLng = center.Lng - lngDelta
	maxLng = center.Lng + lngDelta
	return
}

// PointInPolygon checks if a point is inside a polygon using ray-casting.
// polygon is a list of vertices (closed or open — handles both).
func PointInPolygon(point Point, polygon []Point) bool {
	n := len(polygon)
	if n < 3 {
		return false
	}

	inside := false
	j := n - 1
	for i := 0; i < n; i++ {
		pi, pj := polygon[i], polygon[j]
		if ((pi.Lng > point.Lng) != (pj.Lng > point.Lng)) &&
			(point.Lat < (pj.Lat-pi.Lat)*(point.Lng-pi.Lng)/(pj.Lng-pi.Lng)+pi.Lat) {
			inside = !inside
		}
		j = i
	}
	return inside
}

// Bearing returns the initial bearing (degrees 0–360) from point a to point b.
func Bearing(a, b Point) float64 {
	lat1 := toRad(a.Lat)
	lat2 := toRad(b.Lat)
	dLng := toRad(b.Lng - a.Lng)

	y := math.Sin(dLng) * math.Cos(lat2)
	x := math.Cos(lat1)*math.Sin(lat2) - math.Sin(lat1)*math.Cos(lat2)*math.Cos(dLng)
	bearing := toDeg(math.Atan2(y, x))
	return math.Mod(bearing+360, 360)
}

// MidPoint returns the geographic midpoint between two points.
func MidPoint(a, b Point) Point {
	lat1 := toRad(a.Lat)
	lat2 := toRad(b.Lat)
	lng1 := toRad(a.Lng)
	dLng := toRad(b.Lng - a.Lng)

	bx := math.Cos(lat2) * math.Cos(dLng)
	by := math.Cos(lat2) * math.Sin(dLng)

	lat3 := math.Atan2(
		math.Sin(lat1)+math.Sin(lat2),
		math.Sqrt((math.Cos(lat1)+bx)*(math.Cos(lat1)+bx)+by*by),
	)
	lng3 := lng1 + math.Atan2(by, math.Cos(lat1)+bx)

	return Point{Lat: toDeg(lat3), Lng: toDeg(lng3)}
}

// PolygonArea returns the approximate area of a polygon in square kilometers
// using the Shoelace formula adjusted for spherical coordinates.
func PolygonArea(polygon []Point) float64 {
	n := len(polygon)
	if n < 3 {
		return 0
	}

	area := 0.0
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		area += toRad(polygon[j].Lng-polygon[i].Lng) *
			(2 + math.Sin(toRad(polygon[i].Lat)) + math.Sin(toRad(polygon[j].Lat)))
	}
	area = math.Abs(area) * EarthRadiusKm * EarthRadiusKm / 2
	return area
}

// SnapToGrid rounds coordinates to a given precision (decimal places).
// Useful for cache key generation from coordinates.
func SnapToGrid(p Point, decimals int) Point {
	factor := math.Pow(10, float64(decimals))
	return Point{
		Lat: math.Round(p.Lat*factor) / factor,
		Lng: math.Round(p.Lng*factor) / factor,
	}
}

func toRad(deg float64) float64 { return deg * math.Pi / 180 }
func toDeg(rad float64) float64 { return rad * 180 / math.Pi }
