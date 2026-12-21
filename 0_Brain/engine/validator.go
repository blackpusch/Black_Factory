package brain

import "blackfactory/pkg/bfcore"

type IssueCode = bfcore.IssueCode
type ValidationIssue = bfcore.ValidationIssue
type ValidationReport = bfcore.ValidationReport

const (
	IssueMissingCoreFile      = bfcore.IssueMissingCoreFile
	IssueMissingFrontmatter   = bfcore.IssueMissingFrontmatter
	IssueMalformedFrontmatter = bfcore.IssueMalformedFrontmatter
	IssueMissingField         = bfcore.IssueMissingField
	IssueDuplicateID          = bfcore.IssueDuplicateID
	IssueBrokenLink           = bfcore.IssueBrokenLink
	IssueG4Violation          = bfcore.IssueG4Violation
)

func ValidateDocumentMeta(doc Document) []ValidationIssue {
	return bfcore.ValidateDocumentMeta(doc)
}

func ScanG4(relPath, content string) []ValidationIssue {
	return bfcore.ScanG4(relPath, content)
}

func ValidateVault(root string) (ValidationReport, error) {
	return bfcore.ValidateVault(root)
}

func isOptionalFrontmatterFile(relPath string) bool {
	return bfcore.IsOptionalFrontmatterFile(relPath)
}
