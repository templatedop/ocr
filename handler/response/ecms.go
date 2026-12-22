package response

import (
	"net/http"

	"customer-service/core/port"
)

type EcmsDBUploadFileResponse struct {
	DocumentID         string `json:"document_id"`
	DocCategoryIndexID int32  `json:"doc_category_index_id"`
	FolderPath         string `json:"folder_path"`
	FileName           string `json:"file_name"`
	ObjectPath         string `json:"object_path"`
	FileSize           int64  `json:"file_size"`
}

type EcmsDBUploadResponse struct {
	port.StatusCodeAndMessage
	Files []EcmsDBUploadFileResponse `json:"files,omitempty"`
}

type EcmsDBDownloadFileResponse struct {
	DocumentID  string `json:"document_id"`
	FileName    string `json:"file_name"`
	FileContent string `json:"file_content"`
	FileSize    int64  `json:"file_size"`
}

type EcmsDBDownloadResponse struct {
	port.StatusCodeAndMessage
	Files []EcmsDBDownloadFileResponse `json:"files,omitempty"`
}

func NewEcmsDBUploadResponse(files []EcmsDBUploadFileResponse) *EcmsDBUploadResponse {
	return &EcmsDBUploadResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: http.StatusCreated,
			Success:    true,
			Message:    "File(s) uploaded to ECMS and saved successfully",
		},
		Files: files,
	}
}

func NewEcmsDBDownloadResponse(files []EcmsDBDownloadFileResponse) *EcmsDBDownloadResponse {
	return &EcmsDBDownloadResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: http.StatusOK,
			Success:    true,
			Message:    "Files downloaded from ECMS successfully",
		},
		Files: files,
	}
}
