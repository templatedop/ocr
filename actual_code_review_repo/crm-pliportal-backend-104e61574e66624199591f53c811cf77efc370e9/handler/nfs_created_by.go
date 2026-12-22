package handler

import (
	"strconv"
	"strings"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
)

// channelIMS is the channel value for NFS requests keyed in by an IMS
// (departmental) user on behalf of the customer.
const channelIMS = "IMS"

// imsCreatedBy reports the optional created_by sent by the client when, and
// only when, the request comes from channel=IMS and a positive id was given.
func imsCreatedBy(channel string, createdBy *int64) (int64, bool) {
	if strings.EqualFold(strings.TrimSpace(channel), channelIMS) && createdBy != nil && *createdBy > 0 {
		return *createdBy, true
	}
	return 0, false
}

// resolveCreatedBy returns the value persisted in the created_by column of an
// NFS initiate (service_request + its detail row). For channel=IMS the optional
// created_by from the payload (the IMS user who raised the request) wins;
// otherwise — any other channel, or IMS without created_by — fallback is used
// (the customer / declarant id, as before).
func resolveCreatedBy(channel string, createdBy *int64, fallback string) string {
	if id, ok := imsCreatedBy(channel, createdBy); ok {
		return strconv.FormatInt(id, 10)
	}
	return fallback
}

// resolveUpdatedBy returns the actor recorded in service_request.updated_by on
// NFS confirm / cancel: for a request raised on channel=IMS the optional
// updated_by from the payload (the IMS user) wins; otherwise — CP and every
// other channel, or IMS without updated_by — the customer id.
func resolveUpdatedBy(channel string, updatedBy *int64, customerID int64) string {
	if id, ok := imsCreatedBy(channel, updatedBy); ok {
		return strconv.FormatInt(id, 10)
	}
	return strconv.FormatInt(customerID, 10)
}

// errDataEntryActorRequired is returned when a data-entry call carries no staff
// actor, so the customer id is never recorded in its place.
var errDataEntryActorRequired = &apierrors.AppError{Code: 422, Message: "updated_by is required for data entry"}

// resolveDataEntryBy returns the staff actor recorded on data entry
// (service_request.updated_by + audit_log.performed_by) on every channel: the
// updated_by sent by the caller, else uploaded_by. It never falls back to the
// customer id; "" means no actor was supplied and the caller must reject the
// request with errDataEntryActorRequired.
func resolveDataEntryBy(updatedBy *int64, uploadedBy string) string {
	if updatedBy != nil && *updatedBy > 0 {
		return strconv.FormatInt(*updatedBy, 10)
	}
	return strings.TrimSpace(uploadedBy)
}

// resolveCreatedByID is resolveCreatedBy for tables whose created_by is BIGINT.
func resolveCreatedByID(channel string, createdBy *int64, fallback int64) int64 {
	if id, ok := imsCreatedBy(channel, createdBy); ok {
		return id
	}
	return fallback
}
