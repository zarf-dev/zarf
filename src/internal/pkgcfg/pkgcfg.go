// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package pkgcfg loads and transforms Zarf package definitions.
package pkgcfg

import (
	"context"
	"errors"
	"fmt"
	"slices"

	goyaml "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	internalv1alpha1 "github.com/zarf-dev/zarf/src/internal/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// WithoutMirroredResources returns a package definition with images, image archives, and repositories omitted.
// It does not modify the input definition.
func WithoutMirroredResources(pkg api.Package) api.Package {
	pkg.Components = slices.Clone(pkg.Components)
	for i := range pkg.Components {
		pkg.Components[i].Images = nil
		pkg.Components[i].ImageArchives = nil
		pkg.Components[i].Repositories = nil
	}
	return pkg
}

// Decoder decodes one apiVersion's document into its native package type T and converts that into a Package.
type Decoder[T any] struct {
	version   string
	priority  int
	decode    func(ctx context.Context, node ast.Node) (T, error)
	toPackage func(T) api.Package
}

// V1Alpha1 decodes the v1alpha1 ZarfPackage schema.
var V1Alpha1 = Decoder[v1alpha1.ZarfPackage]{
	version:   v1alpha1.APIVersion,
	priority:  1,
	decode:    decodeV1Alpha1,
	toPackage: convert.PackageFromV1alpha1,
}

// V1Beta1 decodes the v1beta1 Package schema.
var V1Beta1 = Decoder[v1beta1.Package]{
	version:   v1beta1.APIVersion,
	priority:  2,
	decode:    decodeV1Beta1,
	toPackage: convert.PackageFromV1beta1,
}

// knownDecoders lists every apiVersion this Zarf version can decode, type-erased for version
// selection. To add a new version, declare its Decoder above and append it here with a higher
// priority than any existing one.
var knownDecoders = []erasedDecoder{
	V1Alpha1.erase(),
	V1Beta1.erase(),
}

// erasedDecoder is the type-erased view of a Decoder. It retains both the native definition
// and its operational representation so callers can choose the form they need after one parse.
type erasedDecoder struct {
	version  string
	priority int
	decode   func(ctx context.Context, node ast.Node) (any, api.Package, error)
}

// erase drops the native type parameter while retaining both decoded forms.
func (d Decoder[T]) erase() erasedDecoder {
	return erasedDecoder{
		version:  d.version,
		priority: d.priority,
		decode: func(ctx context.Context, node ast.Node) (any, api.Package, error) {
			pkg, err := d.decode(ctx, node)
			if err != nil {
				return nil, api.Package{}, err
			}
			genericPkg := d.toPackage(pkg)
			if err := genericPkg.Validate(); err != nil {
				return nil, api.Package{}, err
			}
			return pkg, genericPkg, nil
		},
	}
}

// ParseAs returns the document matching the decoder's apiVersion from a package definition that may
// contain multiple documents, decoded into its native type.
func ParseAs[T any](ctx context.Context, b []byte, d Decoder[T]) (T, error) {
	var zero T
	docs, err := parseZarfYAMLDocs(b)
	if err != nil {
		return zero, err
	}
	for i, doc := range docs {
		version, err := apiVersionFromNode(doc.Body)
		if err != nil {
			return zero, fmt.Errorf("document %d: reading apiVersion: %w", i, err)
		}
		if normalizeAPIVersion(version) != d.version {
			continue
		}
		return d.decode(ctx, doc.Body)
	}
	return zero, fmt.Errorf("no %q document found in package definition", d.version)
}

// Document retains a selected definition's fields before decoding or migration.
type Document struct {
	decoder erasedDecoder
	node    ast.Node
}

// APIVersion returns the selected document's normalized API version.
func (d Document) APIVersion() string {
	return d.decoder.version
}

// Unmarshal reads the selected document, retaining unknown fields when v is untyped.
func (d Document) Unmarshal(v any) error {
	return goyaml.NodeToValue(d.node, v)
}

// DecodeAs decodes a selected document into the decoder's native package type.
func DecodeAs[T any](ctx context.Context, document Document, decoder Decoder[T]) (T, error) {
	if document.APIVersion() != decoder.version {
		var zero T
		return zero, fmt.Errorf("cannot decode %q document as %q", document.APIVersion(), decoder.version)
	}
	return decoder.decode(ctx, document.node)
}

// SelectDocument parses a definition and selects the highest-priority known API version.
func SelectDocument(ctx context.Context, b []byte) (Document, error) {
	docs, err := parseZarfYAMLDocs(b)
	if err != nil {
		return Document{}, err
	}
	d, node, err := selectDecoder(ctx, docs)
	if err != nil {
		return Document{}, err
	}
	return Document{decoder: d, node: node}, nil
}

// ParseMultiDoc parses a multi doc zarf.yaml file into an operational Package.
// Multi doc definitions may contain one document per apiVersion; the highest-priority known version wins.
func ParseMultiDoc(ctx context.Context, b []byte) (api.Package, error) {
	_, pkg, err := ParseMultiDocNative(ctx, b)
	return pkg, err
}

// ParseMultiDocNative parses a multi-document zarf.yaml once and returns both the selected native
// wire definition and its operational representation.
func ParseMultiDocNative(ctx context.Context, b []byte) (any, api.Package, error) {
	document, err := SelectDocument(ctx, b)
	if err != nil {
		return nil, api.Package{}, err
	}
	return document.decoder.decode(ctx, document.node)
}

func decodeV1Alpha1(ctx context.Context, node ast.Node) (v1alpha1.ZarfPackage, error) {
	var pkg v1alpha1.ZarfPackage
	if err := goyaml.NodeToValue(node, &pkg); err != nil {
		return v1alpha1.ZarfPackage{}, err
	}
	pkg = internalv1alpha1.ApplyMigrations(ctx, pkg)
	return pkg, nil
}

// decodeV1Beta1 decodes a v1beta1 document into its native type. v1beta1 has no v1alpha1-style
// migrations.
func decodeV1Beta1(_ context.Context, node ast.Node) (v1beta1.Package, error) {
	var pkg v1beta1.Package
	if err := goyaml.NodeToValue(node, &pkg); err != nil {
		return v1beta1.Package{}, err
	}
	return pkg, nil
}

// selectDecoder picks the highest-priority known apiVersion among the documents, returning its
// decoder and body node. It errors on a duplicate apiVersion or when no known version is present.
func selectDecoder(ctx context.Context, docs []*ast.DocumentNode) (erasedDecoder, ast.Node, error) {
	l := logger.From(ctx)
	var (
		chosen     erasedDecoder
		chosenNode ast.Node
		found      bool
	)
	seenVersions := map[string]bool{}

	for i, doc := range docs {
		version, err := apiVersionFromNode(doc.Body)
		if err != nil {
			return erasedDecoder{}, nil, fmt.Errorf("document %d: reading apiVersion: %w", i, err)
		}
		d, known := decoderFor(version)
		if !known {
			l.Debug("found unsupported API version during parse", "apiVersion", version)
			continue
		}
		if seenVersions[d.version] {
			return erasedDecoder{}, nil, fmt.Errorf("duplicate apiVersion %q in package definition", d.version)
		}
		seenVersions[d.version] = true
		if !found || d.priority > chosen.priority {
			chosen = d
			chosenNode = doc.Body
			found = true
		}
	}

	if !found {
		return erasedDecoder{}, nil, errors.New("no supported apiVersion found in package definition")
	}
	return chosen, chosenNode, nil
}

func decoderFor(version string) (erasedDecoder, bool) {
	version = normalizeAPIVersion(version)
	for _, d := range knownDecoders {
		if d.version == version {
			return d, true
		}
	}
	return erasedDecoder{}, false
}

// normalizeAPIVersion treats an absent apiVersion as v1alpha1, which predates the required field.
func normalizeAPIVersion(version string) string {
	if version == "" {
		return v1alpha1.APIVersion
	}
	return version
}

func apiVersionFromNode(node ast.Node) (string, error) {
	if node == nil {
		return "", nil
	}
	var probe struct {
		APIVersion string `yaml:"apiVersion"`
	}
	if err := goyaml.NodeToValue(node, &probe); err != nil {
		return "", err
	}
	return probe.APIVersion, nil
}

func parseZarfYAMLDocs(b []byte) ([]*ast.DocumentNode, error) {
	file, err := parser.ParseBytes(b, 0)
	if err != nil {
		return nil, err
	}
	docs := filterEmptyDocs(file.Docs)
	if len(docs) == 0 {
		return nil, errors.New("no package definition found")
	}
	return docs, nil
}

func filterEmptyDocs(docs []*ast.DocumentNode) []*ast.DocumentNode {
	out := make([]*ast.DocumentNode, 0, len(docs))
	for _, d := range docs {
		if d == nil || d.Body == nil {
			continue
		}
		out = append(out, d)
	}
	return out
}
