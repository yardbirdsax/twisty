package diag

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// KMLRoadEntry represents a single road entry parsed from a KML file,
// including its name, description, way IDs, and the start/end coordinates of
// its geometry.
type KMLRoadEntry struct {
	Name        string
	Description string
	WayIDs      []int64
	StartCoord  geo.Coord // first coordinate in the KML linestring
	EndCoord    geo.Coord // last coordinate in the KML linestring
	BBox        BBox      // bounding box of all coordinates
	NumCoords   int       // total number of coordinate points
}

// ParseKMLRoadEntries parses a KML file and returns all road entries whose
// folder name starts with the given prefix. Each entry includes parsed way IDs
// from the description and the start/end coordinates of the geometry.
func ParseKMLRoadEntries(kmlPath, namePrefix string) ([]KMLRoadEntry, error) {
	data, err := os.ReadFile(kmlPath)
	if err != nil {
		return nil, fmt.Errorf("reading KML: %w", err)
	}

	type xmlPlacemark struct {
		LineString struct {
			Coordinates string `xml:"coordinates"`
		} `xml:"LineString"`
	}
	type xmlFolder struct {
		Name        string         `xml:"name"`
		Description string         `xml:"description"`
		Placemarks  []xmlPlacemark `xml:"Placemark"`
	}
	type xmlDoc struct {
		Folders []xmlFolder `xml:"Document>Folder"`
	}

	var doc xmlDoc
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing KML XML: %w", err)
	}

	var entries []KMLRoadEntry
	for _, f := range doc.Folders {
		if !strings.HasPrefix(f.Name, namePrefix) {
			continue
		}

		entry := KMLRoadEntry{
			Name:        f.Name,
			Description: f.Description,
		}

		// Parse way IDs from description.
		if idx := strings.Index(f.Description, "Ways: "); idx >= 0 {
			waysStr := f.Description[idx+len("Ways: "):]
			for _, idStr := range strings.Split(waysStr, ", ") {
				if id, err := strconv.ParseInt(strings.TrimSpace(idStr), 10, 64); err == nil {
					entry.WayIDs = append(entry.WayIDs, id)
				}
			}
		}

		// Parse coordinates from all placemarks (multi-color KML may have
		// multiple placemarks per folder, one per tier run).
		var allCoords []geo.Coord
		for _, pm := range f.Placemarks {
			coords := parseKMLCoordinates(pm.LineString.Coordinates)
			allCoords = append(allCoords, coords...)
		}

		if len(allCoords) > 0 {
			entry.StartCoord = allCoords[0]
			entry.EndCoord = allCoords[len(allCoords)-1]
			entry.BBox = BBoxForCoords(allCoords, 0)
			entry.NumCoords = len(allCoords)
		}

		entries = append(entries, entry)
	}

	return entries, nil
}

// parseKMLCoordinates parses a KML coordinate string ("lon,lat,alt lon,lat,alt ...")
// into a slice of Coords.
func parseKMLCoordinates(s string) []geo.Coord {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Fields(s)
	var coords []geo.Coord
	for _, p := range parts {
		fields := strings.Split(p, ",")
		if len(fields) < 2 {
			continue
		}
		lon, err1 := strconv.ParseFloat(fields[0], 64)
		lat, err2 := strconv.ParseFloat(fields[1], 64)
		if err1 != nil || err2 != nil {
			continue
		}
		coords = append(coords, geo.Coord{Lat: lat, Lon: lon})
	}
	return coords
}

// A palette of distinct colors in KML AABBGGRR format for labelling
// individual ways visually.
var wayColors = []string{
	"FF0000FF", // red
	"FFFF0000", // blue
	"FF00FF00", // green
	"FF00FFFF", // yellow
	"FFFF00FF", // magenta
	"FFFFFF00", // cyan
	"FF0080FF", // orange
	"FF800080", // purple
	"FF008080", // teal
	"FF80FF00", // spring green
	"FF0000A0", // dark red
	"FFA00000", // dark blue
}

// WriteRawWaysKML writes a KML file that renders each Way as a separate
// labeled polyline. Ways are colored in rotation from a palette so overlapping
// or adjacent ways are visually distinguishable. Each way is a KML Folder
// with the way's OSM ID, name, and ref in the folder name and description.
//
// This is intended for diagnostic visualization — it ignores scoring,
// filtering, and aggregation entirely.
func WriteRawWaysKML(w io.Writer, ways []quality.Way) error {
	type kmlLineString struct {
		XMLName     xml.Name `xml:"LineString"`
		Coordinates string   `xml:"coordinates"`
	}
	type kmlStyle struct {
		XMLName   xml.Name `xml:"Style"`
		LineStyle struct {
			XMLName xml.Name `xml:"LineStyle"`
			Color   string   `xml:"color"`
			Width   int      `xml:"width"`
		}
	}
	type kmlPlacemark struct {
		XMLName    xml.Name `xml:"Placemark"`
		Name       string   `xml:"name"`
		Style      kmlStyle
		LineString kmlLineString
	}
	type kmlFolder struct {
		XMLName     xml.Name       `xml:"Folder"`
		Name        string         `xml:"name"`
		Description string         `xml:"description"`
		Placemarks  []kmlPlacemark `xml:"Placemark"`
	}
	type kmlDoc struct {
		XMLName xml.Name    `xml:"Document"`
		Name    string      `xml:"name"`
		Folders []kmlFolder `xml:"Folder"`
	}
	type kmlRoot struct {
		XMLName xml.Name `xml:"kml"`
		XMLNS   string   `xml:"xmlns,attr"`
		Doc     kmlDoc   `xml:"Document"`
	}

	var folders []kmlFolder
	for i, way := range ways {
		if len(way.Geometry) < 2 {
			continue
		}

		// Build coordinate string.
		var coords []string
		for _, c := range way.Geometry {
			coords = append(coords, fmt.Sprintf("%f,%f,0", c.Lon, c.Lat))
		}

		color := wayColors[i%len(wayColors)]
		name := fmt.Sprintf("Way %d", way.ID)
		desc := fmt.Sprintf("name=%s | ref=%s | highway=%s | nodes=%d",
			way.Tags["name"], way.Tags["ref"], way.Tags["highway"], len(way.Geometry))

		pm := kmlPlacemark{
			Name: name,
			LineString: kmlLineString{
				Coordinates: strings.Join(coords, " "),
			},
		}
		pm.Style.LineStyle.Color = color
		pm.Style.LineStyle.Width = 4

		folders = append(folders, kmlFolder{
			Name:        name,
			Description: desc,
			Placemarks:  []kmlPlacemark{pm},
		})
	}

	root := kmlRoot{
		XMLNS: "http://www.opengis.net/kml/2.2",
		Doc: kmlDoc{
			Name:    "Raw Ways",
			Folders: folders,
		},
	}

	out, err := xml.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(w, "%s%s", xml.Header, string(out))
	return err
}
