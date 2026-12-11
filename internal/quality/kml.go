package quality

import (
	"encoding/xml"
	"fmt"
	"math"
	"strings"
)

// KML colors in AABBGGRR format.
var TierColors = map[int]string{
	0: "F000E010", // Green
	1: "F000FFFF", // Yellow
	2: "F000AAFF", // Orange
	3: "F00055FF", // Dark Orange
	4: "F00000FF", // Red
}

// KMLLineWidth is the line width used for all KML placemarks.
const KMLLineWidth = 4

// KML XML structs

type KMLDocument struct {
	XMLName xml.Name    `xml:"kml"`
	XMLNS   string      `xml:"xmlns,attr"`
	Doc     KMLDocInner `xml:"Document"`
}

type KMLDocInner struct {
	Name    string      `xml:"name"`
	Styles  []KMLStyle  `xml:"Style"`
	Folders []KMLFolder `xml:"Folder"`
}

type KMLStyle struct {
	ID        string       `xml:"id,attr"`
	LineStyle KMLLineStyle `xml:"LineStyle"`
}

type KMLLineStyle struct {
	Color string `xml:"color"`
	Width int    `xml:"width"`
}

type KMLFolder struct {
	Name        string          `xml:"name"`
	Description string          `xml:"description"`
	Style       *KMLFolderStyle `xml:"Style,omitempty"`
	Placemarks  []KMLPlacemark  `xml:"Placemark"`
}

type KMLFolderStyle struct {
	ListStyle KMLListStyle `xml:"ListStyle"`
}

type KMLListStyle struct {
	ListItemType string `xml:"listItemType"`
}

type KMLPlacemark struct {
	StyleURL   string        `xml:"styleUrl"`
	LineString KMLLineString `xml:"LineString"`
}

// KMLInlinePlacemark is a placemark that carries its own inline Style element
// instead of referencing a shared style by URL. Used by WriteKMLSingleColor.
type KMLInlinePlacemark struct {
	Style      KMLStyle      `xml:"Style"`
	LineString KMLLineString `xml:"LineString"`
}

// KMLSingleColorFolder is a KML Folder element that uses inline-styled placemarks.
type KMLSingleColorFolder struct {
	Name        string               `xml:"name"`
	Description string               `xml:"description"`
	Style       *KMLFolderStyle      `xml:"Style,omitempty"`
	Placemarks  []KMLInlinePlacemark `xml:"Placemark"`
}

// KMLSingleColorDocInner is the Document element for single-color KML output.
// It has no shared Styles — each placemark carries its own inline style.
type KMLSingleColorDocInner struct {
	Name    string                 `xml:"name"`
	Folders []KMLSingleColorFolder `xml:"Folder"`
}

// KMLSingleColorDocument is the root kml element for single-color output.
type KMLSingleColorDocument struct {
	XMLName xml.Name               `xml:"kml"`
	XMLNS   string                 `xml:"xmlns,attr"`
	Doc     KMLSingleColorDocInner `xml:"Document"`
}

type KMLLineString struct {
	Coordinates string `xml:"coordinates"`
}

// CurvatureColorLevel maps a total curvature score to a color level (0-511)
// using a logarithmic scale for better visual differentiation at lower scores.
// The algorithm matches the Curvature project's SingleColorKmlOutput.level_for_curvature.
// Level 0 means "at or below minCurvature" (renders as green). Levels 1-511
// represent the yellow→red→magenta gradient.
func CurvatureColorLevel(score, minCurvature, maxCurvature float64) int {
	if score < minCurvature {
		return 0
	}
	pct := (score - minCurvature) / (maxCurvature - minCurvature)
	if pct > 1 {
		pct = 1
	}
	// Logarithmic scale: y = 1 - 1/(10^(x*2))
	colorPct := 1 - 1/math.Pow(10, pct*0.75)
	return int(math.Round(510*colorPct)) + 1
}

// GradientColor returns a KML AABBGGRR color string for the given level (0-511).
// Level 0 returns green (same as tier 0). Levels 1-256 are yellow→red.
// Levels 257-511 are red→magenta.
func GradientColor(level int) string {
	if level <= 0 {
		return TierColors[0] // green
	}
	if level <= 256 {
		// Yellow (FF,FF,00) → Red (FF,00,00)
		// KML AABBGGRR: alpha=FF, blue=00, green=variable, red=FF
		green := 255 - (level-1)*255/255
		return fmt.Sprintf("FF00%02XFF", green)
	}
	// Red (FF,00,00) → Magenta (FF,00,FF)
	// KML AABBGGRR: alpha=FF, blue=variable, green=00, red=FF
	blue := (level - 257) * 255 / 254
	return fmt.Sprintf("FF%02X00FF", blue)
}

// GradientColorCSS returns a CSS #RRGGBB color string for the given level (0-511).
// Converts the KML AABBGGRR output of GradientColor to CSS format.
func GradientColorCSS(level int) string {
	kml := GradientColor(level) // KML AABBGGRR format, e.g. level 1 → "FF00FFFF" (yellow)
	// GradientColor always returns an 8-character string; these slices are safe.
	return "#" + strings.ToLower(kml[6:8]+kml[4:6]+kml[2:4])
}
