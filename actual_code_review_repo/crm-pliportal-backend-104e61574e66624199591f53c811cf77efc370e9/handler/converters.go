package handler

import (
	"customer-service/core/workflowdto"
	resp "customer-service/handler/response"
)

// ToWorkflowInput — convert handler request DTO to workflow input DTO.
// Keeps the workflow package independent of HTTP-layer types.
func (r CreateCustomerRequest) ToWorkflowInput() workflowdto.CustomerCreateInput {
	in := workflowdto.CustomerCreateInput{
		IdempotencyKey: r.IdempotencyKey,
		ProductType:    r.ProductType,
		Identity: workflowdto.IdentityInput{
			FirstName:             r.Identity.FirstName,
			MiddleName:            r.Identity.MiddleName,
			LastName:              r.Identity.LastName,
			DOB:                   r.Identity.DOB,
			Gender:                r.Identity.Gender,
			Nationality:           r.Identity.Nationality,
			MaritalStatus:         r.Identity.MaritalStatus,
			Salutation:            r.Identity.Salutation,
			FatherName:            r.Identity.FatherName,
			HusbandName:           r.Identity.HusbandName,
			EIAID:                 r.Identity.EIAID,
			CKYCNumber:            r.Identity.CKYCNumber,
			GCIFId:                r.Identity.GCIFId,
			IsInsuredProposerSame: r.Identity.IsInsuredProposerSame,
		},
		KYC: workflowdto.KYCInput{
			IDProof: workflowdto.DocumentUpload{
				DocumentType: r.KYC.IDProof.DocumentType,
				FileName:     r.KYC.IDProof.FileName,
				MimeType:     r.KYC.IDProof.MimeType,
				FileBase64:   r.KYC.IDProof.FileBase64,
			},
			AddressProof: workflowdto.DocumentUpload{
				DocumentType: r.KYC.AddressProof.DocumentType,
				FileName:     r.KYC.AddressProof.FileName,
				MimeType:     r.KYC.AddressProof.MimeType,
				FileBase64:   r.KYC.AddressProof.FileBase64,
			},
		},
	}

	if r.Documents != nil {
		in.Documents = &workflowdto.DocumentRefsInput{
			AadhaarHash:   r.Documents.AadhaarHash,
			PANHash:       r.Documents.PANHash,
			AadhaarMasked: r.Documents.AadhaarMasked,
			PANNumber:     r.Documents.PANNumber,
			Aadhaar:       r.Documents.Aadhaar,
			PAN:           r.Documents.PAN,
		}
	}

	for _, a := range r.Addresses {
		in.Addresses = append(in.Addresses, workflowdto.AddressInput{
			AddressType:  a.AddressType,
			Line1:        a.Line1,
			Line2:        a.Line2,
			Village:      a.Village,
			Mandal:       a.Mandal,
			City:         a.City,
			District:     a.District,
			State:        a.State,
			Country:      a.Country,
			PinCode:      a.PinCode,
			ChangeReason: a.ChangeReason,
		})
	}

	for _, c := range r.Contacts {
		in.Contacts = append(in.Contacts, workflowdto.ContactInput{
			ContactType:  c.ContactType,
			ContactValue: c.ContactValue,
			IsPrimary:    c.IsPrimary,
		})
	}

	return in
}

func mapDedupMatches(matches []workflowdto.DedupMatch) []resp.DedupMatchResponse {
	out := make([]resp.DedupMatchResponse, 0, len(matches))
	for _, m := range matches {
		out = append(out, resp.DedupMatchResponse{
			CustomerID:     m.CustomerID,
			CustomerNumber: m.CustomerNumber,
			FirstName:      m.FirstName,
			LastName:       m.LastName,
			DOB:            m.DOB,
			MatchedFields:  m.MatchedFields,
			MatchScore:     m.MatchScore,
		})
	}
	return out
}
