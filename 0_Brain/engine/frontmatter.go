package brain

import "blackfactory/pkg/bfcore"

// Los tipos y errores se comparten con bfcore para conservar la API de Brain.
type Frontmatter = bfcore.Frontmatter
type Link = bfcore.Link
type Document = bfcore.Document

var ErrMalformedFrontmatter = bfcore.ErrMalformedFrontmatter

func NormalizeRelPath(p string) string {
	return bfcore.NormalizeRelPath(p)
}

func ParseFile(root, absPath string) (Document, error) {
	return bfcore.ParseFile(root, absPath)
}

func ParseDocument(relPath, content string) (Document, error) {
	return bfcore.ParseDocument(relPath, content)
}

func normalizeMarkdownContent(content string) string {
	return bfcore.NormalizeMarkdownContent(content)
}

func ExtractRelativeLinks(body string, startLine int) []Link {
	return bfcore.ExtractRelativeLinks(body, startLine)
}

func ListVaultMarkdownFiles(root string) ([]string, error) {
	return bfcore.ListVaultMarkdownFiles(root)
}

func LoadVaultDocs(root string) ([]Document, error) {
	return bfcore.LoadVaultDocs(root)
}
