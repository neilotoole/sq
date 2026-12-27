package cli

import (
	"time"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

func exampleAddedSource() *source.Source {
	return &source.Source{
		Handle:   "@sakila",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3:///home/alex/sakila.db"),
	}
}

func exampleMovedGroup() *source.Group {
	g, err := exampleCollection().Tree("sakila")
	panicOn(err)
	return g
}

func exampleConfiguredSource() *source.Source {
	pg := sakilaSource()
	return &source.Source{
		Handle: pg.Handle, Type: pg.Driver, Location: pg.Location,
		Options: options.Options{"conn.max-open": 10, "conn.open-timeout": 30 * time.Second},
	}
}

func exampleCollection() *source.Collection {
	coll := &source.Collection{}
	src := exampleConfiguredSource()
	panicOn(coll.Add(src))
	_, err := coll.SetActive(src.Handle, false)
	panicOn(err)
	panicOn(coll.SetActiveGroup(source.RootGroup))
	return coll
}

func exampleSourceGroup() *source.Group {
	g, err := exampleCollection().Tree(source.RootGroup)
	panicOn(err)
	return g
}

// exampleRecord returns src as sq writes it. The example locations have no
// secrets to mask.
func exampleRecord(src *source.Source) *source.Record {
	return src.Record(location.Loc.Reveal)
}

// exampleGroupRecord returns g as sq writes it.
func exampleGroupRecord(g *source.Group) *source.GroupRecord {
	return g.Record(location.Loc.Reveal)
}
