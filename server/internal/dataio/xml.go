package dataio

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// node is an XML element read whole: its name, its attributes and its
// children, in the order they appeared.
type node struct {
	Name  string
	Attrs map[string]string
	// Text is the element's character data with the whitespace a pretty
	// printer added around it removed, which is what a record element read as
	// a field needs.
	Text string
	// RawText is that same character data exactly as the file wrote it. A
	// FileMaker <DATA> element holds one field's value, so trimming it changes
	// the data: a text field whose value is " 12 " is not "12" (#90).
	RawText  string
	Children []*node
}

// value is the element's text as data: exactly what the file holds, unless all
// it holds is the whitespace of a pretty printer, which is a blank value.
func (n *node) value() string {
	if strings.TrimSpace(n.RawText) == "" {
		return ""
	}
	return n.RawText
}

// parseXML reads records out of an XML file.
//
// Two shapes are understood:
//
//   - **FMPXMLRESULT**, which FileMaker writes: the field names are in
//     METADATA and the rows in RESULTSET/ROW/COL/DATA.
//   - **A repeating element**: whichever element appears most often with child
//     elements of its own is taken as the record, and its children are the
//     fields. `<customers><customer><name>…</name></customer>…</customers>` is
//     the usual shape and reads without being told anything.
//
// Attributes of a record element are read as fields too, named `@attr`, so an
// `id="3"` is not lost.
func parseXML(data []byte, opts Options) (*Table, error) {
	root, err := decodeXML(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSource, err)
	}

	if table, ok := parseFMPXMLResult(root, opts); ok {
		return table, nil
	}

	element := strings.TrimSpace(opts.RecordElement)
	if element == "" {
		element = mostRepeatedElement(root)
	}
	if element == "" {
		return nil, fmt.Errorf("%w: no element repeats, so there are no records to read",
			ErrInvalidSource)
	}

	records := make([]*node, 0, 64)
	collect(root, element, &records)
	if len(records) == 0 {
		return nil, fmt.Errorf("%w: no <%s> elements", ErrInvalidSource, element)
	}

	// Every field any record has, in the order they were first seen, so the
	// columns read the way the file does.
	columns := make([]string, 0, 16)
	seen := map[string]bool{}
	for _, record := range records {
		for name := range record.Attrs {
			key := "@" + name
			if !seen[key] {
				seen[key] = true
				columns = append(columns, key)
			}
		}
		for _, child := range record.Children {
			if !seen[child.Name] {
				seen[child.Name] = true
				columns = append(columns, child.Name)
			}
		}
	}
	// Attributes come out of a map, so their order is fixed here to keep a
	// file's columns the same from one read to the next.
	sortAttributesFirst(columns)

	if len(columns) > opts.Limits.MaxColumns {
		return nil, fmt.Errorf("%w: %d columns, and the limit is %d",
			ErrSourceTooLarge, len(columns), opts.Limits.MaxColumns)
	}

	rows := make([][]string, 0, len(records))
	truncated := false
	for _, record := range records {
		if len(rows) >= opts.Limits.MaxRows {
			truncated = true
			break
		}
		row := make([]string, len(columns))
		for i, column := range columns {
			if strings.HasPrefix(column, "@") {
				row[i] = record.Attrs[strings.TrimPrefix(column, "@")]
				continue
			}
			for _, child := range record.Children {
				if child.Name == column {
					row[i] = child.Text
					break
				}
			}
		}
		rows = append(rows, row)
	}

	return &Table{Columns: columns, Rows: rows, Truncated: truncated}, nil
}

// sortAttributesFirst puts the `@attr` columns before the child elements, each
// group alphabetically, so a file reads the same way every time.
func sortAttributesFirst(columns []string) {
	sort.SliceStable(columns, func(i, j int) bool {
		ai := strings.HasPrefix(columns[i], "@")
		aj := strings.HasPrefix(columns[j], "@")
		if ai != aj {
			return ai
		}
		if ai {
			return columns[i] < columns[j]
		}
		return false // child elements keep the order they appeared in
	})
}

func decodeXML(data []byte) (*node, error) {
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	decoder.Strict = false
	// An entity nothing declared is left as it is rather than failing the
	// file, which is what most exports need.
	decoder.Entity = xml.HTMLEntity

	root := &node{Name: "", Attrs: map[string]string{}}
	stack := []*node{root}

	for {
		token, err := decoder.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			child := &node{Name: t.Name.Local, Attrs: map[string]string{}}
			for _, attr := range t.Attr {
				child.Attrs[attr.Name.Local] = attr.Value
			}
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, child)
			stack = append(stack, child)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			current := stack[len(stack)-1]
			current.Text += string(t)
			current.RawText += string(t)
		}
	}

	trimText(root)
	if len(root.Children) == 0 {
		return nil, fmt.Errorf("the file holds no XML elements")
	}
	return root, nil
}

func trimText(n *node) {
	n.Text = strings.TrimSpace(n.Text)
	for _, child := range n.Children {
		trimText(child)
	}
}

// mostRepeatedElement is the element that appears most often while having
// children of its own, which is what a record looks like.
func mostRepeatedElement(root *node) string {
	counts := map[string]int{}
	var walk func(*node)
	walk = func(n *node) {
		for _, child := range n.Children {
			if len(child.Children) > 0 {
				counts[child.Name]++
			}
			walk(child)
		}
	}
	walk(root)

	best, bestCount := "", 0
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names) // a tie resolves the same way every time
	for _, name := range names {
		if counts[name] > bestCount {
			best, bestCount = name, counts[name]
		}
	}
	return best
}

func collect(n *node, name string, into *[]*node) {
	for _, child := range n.Children {
		if child.Name == name {
			*into = append(*into, child)
			continue // a record inside a record is not another record
		}
		collect(child, name, into)
	}
}

// ParseFMPXMLResult streams a FileMaker FMPXMLRESULT export from r without
// building an in-memory DOM tree, enforcing limits.MaxBytes, limits.MaxColumns,
// and limits.MaxRows (#282). Returns ErrNotFMPXMLResult when r holds valid XML
// that is not an FMPXMLRESULT document.
func ParseFMPXMLResult(r io.Reader, limits Limits) (*Table, error) {
	limits = limits.orDefaults()
	lr := &limitedReader{r: r, remaining: limits.MaxBytes}
	decoder := xml.NewDecoder(lr)
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity

	var (
		sawAnyElement bool
		foundFMPXML   bool
		inFMPXML      bool
		fmDepth       int
		depth         int

		inMetadata  bool
		inResultset bool
		inRow       bool
		inCol       bool
		inData      bool

		columns   = make([]string, 0, 16)
		rows      = make([][]string, 0, 64)
		recordIDs []string
		modIDs    []string
		truncated bool

		curRow      []string
		curRecordID string
		curModID    string
		curColParts []string
		dataBuf     strings.Builder
	)

	attrValue := func(attrs []xml.Attr, name string) string {
		for _, a := range attrs {
			if a.Name.Local == name {
				return a.Value
			}
		}
		return ""
	}

	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if errors.Is(err, errStreamTooLarge) {
				return nil, fmt.Errorf("%w: exceeds the limit of %d bytes", ErrSourceTooLarge, limits.MaxBytes)
			}
			return nil, fmt.Errorf("%w: %v", ErrInvalidSource, err)
		}

		switch t := token.(type) {
		case xml.StartElement:
			sawAnyElement = true
			depth++
			if !inFMPXML {
				if t.Name.Local == "FMPXMLRESULT" && !foundFMPXML {
					foundFMPXML = true
					inFMPXML = true
					fmDepth = depth
				}
				continue
			}

			switch {
			case depth == fmDepth+1:
				switch t.Name.Local {
				case "METADATA":
					inMetadata = true
				case "RESULTSET":
					inResultset = true
				}
			case inMetadata && depth == fmDepth+2 && t.Name.Local == "FIELD":
				if len(columns) >= limits.MaxColumns {
					return nil, fmt.Errorf("%w: %d columns, and the limit is %d",
						ErrSourceTooLarge, len(columns)+1, limits.MaxColumns)
				}
				name := attrValue(t.Attr, "NAME")
				if name == "" {
					name = fmt.Sprintf("Column %d", len(columns)+1)
				}
				columns = append(columns, name)
			case inResultset && depth == fmDepth+2 && t.Name.Local == "ROW":
				if len(rows) >= limits.MaxRows {
					truncated = true
					goto done
				}
				inRow = true
				curRow = make([]string, 0, len(columns))
				curRecordID = attrValue(t.Attr, "RECORDID")
				curModID = attrValue(t.Attr, "MODID")
			case inRow && depth == fmDepth+3 && t.Name.Local == "COL":
				inCol = true
				curColParts = curColParts[:0]
			case inCol && depth == fmDepth+4 && t.Name.Local == "DATA":
				inData = true
				dataBuf.Reset()
			}

		case xml.EndElement:
			if inFMPXML {
				switch {
				case inData && depth == fmDepth+4 && t.Name.Local == "DATA":
					curColParts = append(curColParts, dataBuf.String())
					inData = false
				case inCol && depth == fmDepth+3 && t.Name.Local == "COL":
					curRow = append(curRow, strings.Join(curColParts, "\x1d"))
					inCol = false
				case inRow && depth == fmDepth+2 && t.Name.Local == "ROW":
					rows = append(rows, curRow)
					recordIDs = append(recordIDs, strings.TrimSpace(curRecordID))
					modIDs = append(modIDs, strings.TrimSpace(curModID))
					inRow = false
				case depth == fmDepth+1:
					if t.Name.Local == "METADATA" {
						inMetadata = false
					} else if t.Name.Local == "RESULTSET" {
						inResultset = false
					}
				case depth == fmDepth && t.Name.Local == "FMPXMLRESULT":
					inFMPXML = false
					inMetadata = false
					inResultset = false
					inRow = false
					inCol = false
					inData = false
				}
			}
			if depth > 0 {
				depth--
			}

		case xml.CharData:
			if inData && depth == fmDepth+4 {
				dataBuf.Write(t)
			}
		}
	}

done:
	if !sawAnyElement {
		return nil, fmt.Errorf("%w: the file holds no XML elements", ErrInvalidSource)
	}
	if !foundFMPXML || (len(columns) == 0 && len(rows) == 0) {
		return nil, ErrNotFMPXMLResult
	}
	return &Table{
		Columns:   columns,
		Rows:      rows,
		Truncated: truncated,
		RecordIDs: recordIDs,
		ModIDs:    modIDs,
	}, nil
}

var errStreamTooLarge = errors.New("stream exceeds byte limit")

type limitedReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, errStreamTooLarge
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

// parseFMPXMLResult reads the grammar FileMaker exports, where the field names
// are in METADATA and the values in RESULTSET/ROW/COL/DATA.
func parseFMPXMLResult(root *node, opts Options) (*Table, bool) {
	var result *node
	var find func(*node)
	find = func(n *node) {
		for _, child := range n.Children {
			if child.Name == "FMPXMLRESULT" {
				result = child
				return
			}
			find(child)
		}
	}
	find(root)
	if result == nil {
		return nil, false
	}

	columns := make([]string, 0, 16)
	for _, child := range result.Children {
		if child.Name != "METADATA" {
			continue
		}
		for _, field := range child.Children {
			if field.Name == "FIELD" {
				name := field.Attrs["NAME"]
				if name == "" {
					name = fmt.Sprintf("Column %d", len(columns)+1)
				}
				columns = append(columns, name)
			}
		}
	}

	rows := make([][]string, 0, 64)
	var recordIDs, modIDs []string
	truncated := false
	for _, child := range result.Children {
		if child.Name != "RESULTSET" {
			continue
		}
		for _, row := range child.Children {
			if row.Name != "ROW" {
				continue
			}
			if len(rows) >= opts.Limits.orDefaults().MaxRows {
				truncated = true
				break
			}
			values := make([]string, 0, len(columns))
			for _, col := range row.Children {
				if col.Name != "COL" {
					continue
				}
				// A repeating field has one DATA element per repetition; they
				// are joined with the group separator (0x1D), the character
				// FileMaker separates repetitions with in tab and CSV files,
				// so an import can spread them over the field's repetitions
				// (or, into a field that does not repeat, keep them one per
				// line as File4Base holds several values in a field, #31).
				parts := make([]string, 0, 1)
				for _, dataNode := range col.Children {
					if dataNode.Name == "DATA" {
						// Whitespace inside DATA is the field's value, including
						// whitespace-only text; indentation outside it is separate.
						parts = append(parts, dataNode.RawText)
					}
				}
				values = append(values, strings.Join(parts, "\x1d"))
			}
			rows = append(rows, values)
			recordIDs = append(recordIDs, strings.TrimSpace(row.Attrs["RECORDID"]))
			modIDs = append(modIDs, strings.TrimSpace(row.Attrs["MODID"]))
		}
	}

	if len(columns) == 0 && len(rows) == 0 {
		return nil, false
	}
	return &Table{Columns: columns, Rows: rows, Truncated: truncated, RecordIDs: recordIDs, ModIDs: modIDs}, true
}
