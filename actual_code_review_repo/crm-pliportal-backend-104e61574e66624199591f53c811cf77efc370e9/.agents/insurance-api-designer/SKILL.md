---
name: Insurance API Designer
description: Design REST and gRPC APIs for insurance microservices with OpenAPI specifications, event schemas, versioning strategies, and comprehensive documentation
---

# Insurance API Designer Skill

## Purpose
Design comprehensive REST and gRPC APIs for insurance microservices, creating OpenAPI 3.0 specifications, gRPC proto files, event schemas, API versioning strategies, and complete documentation with examples.

## When to Use
- Designing REST APIs for insurance services
- Creating gRPC service definitions
- Defining event schemas for async messaging
- API versioning and evolution strategies
- Request/response modeling
- Error handling patterns
- Authentication & authorization specifications
- Rate limiting and throttling design

## Key Capabilities

### 1. REST API Design
- Resource-oriented design
- HTTP methods (GET, POST, PUT, PATCH, DELETE)
- Proper status codes
- Pagination, filtering, sorting
- HATEOAS (optional)
- Idempotency
- Bulk operations

### 2. gRPC API Design
- Service and method definitions
- Message types
- Streaming (unary, server, client, bidirectional)
- Error handling with status codes
- Metadata for cross-cutting concerns

### 3. Event Schema Design
- Event naming conventions
- Payload structure (JSON Schema)
- Versioning with backward compatibility
- Envelope pattern (metadata + payload)
- Event types (created, updated, deleted, status_changed)

### 4. API Versioning
- URL versioning (/v1/, /v2/)
- Header versioning
- Breaking vs non-breaking changes
- Deprecation strategies
- Migration guides

## Output Format

### OpenAPI 3.0 Specification

```yaml
openapi: 3.0.3
info:
  title: Policy Service API
  version: 1.0.0
  description: API for managing insurance policies
  contact:
    name: API Support
    email: api@insurance.com

servers:
  - url: https://api.insurance.com/v1
    description: Production
  - url: https://api-staging.insurance.com/v1
    description: Staging

security:
  - BearerAuth: []

paths:
  /policies:
    post:
      summary: Create a new policy
      operationId: createPolicy
      tags: [Policies]
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/CreatePolicyRequest'
            examples:
              term_policy:
                summary: Term life policy
                value:
                  policy_type: "TERM_LIFE"
                  customer_id: "cust_123"
                  sum_assured: 1000000
                  term_years: 20
                  premium_mode: "ANNUAL"
      responses:
        '201':
          description: Policy created successfully
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/PolicyResponse'
        '400':
          description: Invalid request
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/ErrorResponse'
        '401':
          description: Unauthorized
        '409':
          description: Policy already exists
          
    get:
      summary: List policies
      operationId: listPolicies
      tags: [Policies]
      parameters:
        - name: customer_id
          in: query
          schema:
            type: string
          description: Filter by customer ID
        - name: status
          in: query
          schema:
            type: string
            enum: [ACTIVE, LAPSED, SURRENDERED]
        - name: page
          in: query
          schema:
            type: integer
            minimum: 1
            default: 1
        - name: limit
          in: query
          schema:
            type: integer
            minimum: 1
            maximum: 100
            default: 20
        - name: sort_by
          in: query
          schema:
            type: string
            enum: [created_at, policy_number]
            default: created_at
        - name: order
          in: query
          schema:
            type: string
            enum: [asc, desc]
            default: desc
      responses:
        '200':
          description: List of policies
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/PolicyListResponse'

  /policies/{policy_id}:
    get:
      summary: Get policy by ID
      operationId: getPolicy
      tags: [Policies]
      parameters:
        - name: policy_id
          in: path
          required: true
          schema:
            type: string
            format: uuid
      responses:
        '200':
          description: Policy details
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/PolicyResponse'
        '404':
          description: Policy not found
          
    put:
      summary: Update policy
      operationId: updatePolicy
      tags: [Policies]
      parameters:
        - name: policy_id
          in: path
          required: true
          schema:
            type: string
            format: uuid
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/UpdatePolicyRequest'
      responses:
        '200':
          description: Policy updated
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/PolicyResponse'
        '404':
          description: Policy not found
        '409':
          description: Conflict (optimistic locking)
          
    delete:
      summary: Delete policy (soft delete)
      operationId: deletePolicy
      tags: [Policies]
      parameters:
        - name: policy_id
          in: path
          required: true
          schema:
            type: string
            format: uuid
      responses:
        '204':
          description: Policy deleted
        '404':
          description: Policy not found

  /policies/{policy_id}/activate:
    post:
      summary: Activate policy
      operationId: activatePolicy
      tags: [Policies]
      parameters:
        - name: policy_id
          in: path
          required: true
          schema:
            type: string
            format: uuid
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/ActivatePolicyRequest'
      responses:
        '200':
          description: Policy activated
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/PolicyResponse'
        '400':
          description: Cannot activate (e.g., payment pending)
        '404':
          description: Policy not found

components:
  securitySchemes:
    BearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT

  schemas:
    CreatePolicyRequest:
      type: object
      required:
        - policy_type
        - customer_id
        - sum_assured
        - term_years
        - premium_mode
      properties:
        policy_type:
          type: string
          enum: [TERM_LIFE, ENDOWMENT, WHOLE_LIFE, ULIP, HEALTH]
        customer_id:
          type: string
          format: uuid
        sum_assured:
          type: number
          format: double
          minimum: 100000
          maximum: 10000000
        term_years:
          type: integer
          minimum: 5
          maximum: 40
        premium_mode:
          type: string
          enum: [ANNUAL, SEMI_ANNUAL, QUARTERLY, MONTHLY]
        riders:
          type: array
          items:
            $ref: '#/components/schemas/RiderRequest'

    RiderRequest:
      type: object
      required:
        - rider_type
        - sum_assured
      properties:
        rider_type:
          type: string
          enum: [ACCIDENTAL_DEATH, CRITICAL_ILLNESS, WAIVER_OF_PREMIUM]
        sum_assured:
          type: number
          format: double

    PolicyResponse:
      type: object
      properties:
        id:
          type: string
          format: uuid
        policy_number:
          type: string
          pattern: '^POL-\d{10}$'
        policy_type:
          type: string
        customer_id:
          type: string
          format: uuid
        sum_assured:
          type: number
          format: double
        term_years:
          type: integer
        premium_mode:
          type: string
        annual_premium:
          type: number
          format: double
        status:
          type: string
          enum: [QUOTE, ISSUED, ACTIVE, LAPSED, SURRENDERED, MATURED]
        issue_date:
          type: string
          format: date
        maturity_date:
          type: string
          format: date
        riders:
          type: array
          items:
            $ref: '#/components/schemas/RiderResponse'
        created_at:
          type: string
          format: date-time
        updated_at:
          type: string
          format: date-time
        version:
          type: integer
          description: For optimistic locking

    RiderResponse:
      type: object
      properties:
        id:
          type: string
          format: uuid
        rider_type:
          type: string
        sum_assured:
          type: number
        annual_premium:
          type: number
        status:
          type: string

    PolicyListResponse:
      type: object
      properties:
        data:
          type: array
          items:
            $ref: '#/components/schemas/PolicyResponse'
        pagination:
          $ref: '#/components/schemas/PaginationMetadata'

    PaginationMetadata:
      type: object
      properties:
        page:
          type: integer
        limit:
          type: integer
        total_count:
          type: integer
        total_pages:
          type: integer
        has_next:
          type: boolean
        has_previous:
          type: boolean

    ErrorResponse:
      type: object
      properties:
        error:
          type: object
          properties:
            code:
              type: string
              example: INVALID_REQUEST
            message:
              type: string
              example: Validation failed
            details:
              type: array
              items:
                type: object
                properties:
                  field:
                    type: string
                  message:
                    type: string
            request_id:
              type: string
              format: uuid
            timestamp:
              type: string
              format: date-time
```

### gRPC Proto File

```protobuf
syntax = "proto3";

package insurance.policy.v1;

option go_package = "github.com/insurance/policy-service/proto/v1";

import "google/protobuf/timestamp.proto";
import "google/protobuf/empty.proto";

service PolicyService {
  // Create a new policy
  rpc CreatePolicy(CreatePolicyRequest) returns (PolicyResponse);
  
  // Get policy by ID
  rpc GetPolicy(GetPolicyRequest) returns (PolicyResponse);
  
  // List policies with filtering
  rpc ListPolicies(ListPoliciesRequest) returns (ListPoliciesResponse);
  
  // Update policy
  rpc UpdatePolicy(UpdatePolicyRequest) returns (PolicyResponse);
  
  // Delete policy (soft delete)
  rpc DeletePolicy(DeletePolicyRequest) returns (google.protobuf.Empty);
  
  // Activate policy
  rpc ActivatePolicy(ActivatePolicyRequest) returns (PolicyResponse);
  
  // Stream policy updates
  rpc WatchPolicy(WatchPolicyRequest) returns (stream PolicyEvent);
}

message CreatePolicyRequest {
  PolicyType policy_type = 1;
  string customer_id = 2;
  double sum_assured = 3;
  int32 term_years = 4;
  PremiumMode premium_mode = 5;
  repeated RiderRequest riders = 6;
}

message GetPolicyRequest {
  string policy_id = 1;
}

message ListPoliciesRequest {
  string customer_id = 1;
  PolicyStatus status = 2;
  int32 page = 3;
  int32 limit = 4;
  string sort_by = 5;
  SortOrder order = 6;
}

message ListPoliciesResponse {
  repeated PolicyResponse policies = 1;
  PaginationMetadata pagination = 2;
}

message PolicyResponse {
  string id = 1;
  string policy_number = 2;
  PolicyType policy_type = 3;
  string customer_id = 4;
  double sum_assured = 5;
  int32 term_years = 6;
  PremiumMode premium_mode = 7;
  double annual_premium = 8;
  PolicyStatus status = 9;
  string issue_date = 10;
  string maturity_date = 11;
  repeated RiderResponse riders = 12;
  google.protobuf.Timestamp created_at = 13;
  google.protobuf.Timestamp updated_at = 14;
  int64 version = 15;
}

enum PolicyType {
  POLICY_TYPE_UNSPECIFIED = 0;
  TERM_LIFE = 1;
  ENDOWMENT = 2;
  WHOLE_LIFE = 3;
  ULIP = 4;
  HEALTH = 5;
}

enum PolicyStatus {
  POLICY_STATUS_UNSPECIFIED = 0;
  QUOTE = 1;
  ISSUED = 2;
  ACTIVE = 3;
  LAPSED = 4;
  SURRENDERED = 5;
  MATURED = 6;
}

enum PremiumMode {
  PREMIUM_MODE_UNSPECIFIED = 0;
  ANNUAL = 1;
  SEMI_ANNUAL = 2;
  QUARTERLY = 3;
  MONTHLY = 4;
}

enum SortOrder {
  SORT_ORDER_UNSPECIFIED = 0;
  ASC = 1;
  DESC = 2;
}

message RiderRequest {
  RiderType rider_type = 1;
  double sum_assured = 2;
}

message RiderResponse {
  string id = 1;
  RiderType rider_type = 2;
  double sum_assured = 3;
  double annual_premium = 4;
  string status = 5;
}

enum RiderType {
  RIDER_TYPE_UNSPECIFIED = 0;
  ACCIDENTAL_DEATH = 1;
  CRITICAL_ILLNESS = 2;
  WAIVER_OF_PREMIUM = 3;
}

message PaginationMetadata {
  int32 page = 1;
  int32 limit = 2;
  int64 total_count = 3;
  int32 total_pages = 4;
  bool has_next = 5;
  bool has_previous = 6;
}

message PolicyEvent {
  string event_id = 1;
  string policy_id = 2;
  string event_type = 3;
  google.protobuf.Timestamp timestamp = 4;
}
```

### Event Schema (JSON Schema)

```json
{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "title": "PolicyCreated",
  "description": "Event published when a new policy is created",
  "type": "object",
  "required": ["event_id", "event_type", "timestamp", "version", "data"],
  "properties": {
    "event_id": {
      "type": "string",
      "format": "uuid",
      "description": "Unique event identifier"
    },
    "event_type": {
      "type": "string",
      "const": "policy.created",
      "description": "Event type identifier"
    },
    "timestamp": {
      "type": "string",
      "format": "date-time",
      "description": "Event occurrence timestamp (ISO 8601)"
    },
    "version": {
      "type": "string",
      "pattern": "^\\d+\\.\\d+\\.\\d+$",
      "description": "Event schema version (semver)"
    },
    "correlation_id": {
      "type": "string",
      "format": "uuid",
      "description": "Request correlation ID for tracing"
    },
    "causation_id": {
      "type": "string",
      "format": "uuid",
      "description": "ID of event that caused this event"
    },
    "metadata": {
      "type": "object",
      "properties": {
        "user_id": {
          "type": "string",
          "description": "User who triggered the event"
        },
        "source_system": {
          "type": "string",
          "description": "System that generated the event"
        }
      }
    },
    "data": {
      "type": "object",
      "description": "Event payload",
      "required": ["policy_id", "policy_number", "customer_id", "policy_type"],
      "properties": {
        "policy_id": {
          "type": "string",
          "format": "uuid"
        },
        "policy_number": {
          "type": "string",
          "pattern": "^POL-\\d{10}$"
        },
        "customer_id": {
          "type": "string",
          "format": "uuid"
        },
        "policy_type": {
          "type": "string",
          "enum": ["TERM_LIFE", "ENDOWMENT", "WHOLE_LIFE", "ULIP", "HEALTH"]
        },
        "sum_assured": {
          "type": "number",
          "minimum": 0
        },
        "annual_premium": {
          "type": "number",
          "minimum": 0
        },
        "status": {
          "type": "string",
          "enum": ["QUOTE", "ISSUED"]
        },
        "created_at": {
          "type": "string",
          "format": "date-time"
        }
      }
    }
  }
}
```

## API Design Patterns

### 1. Resource Naming
- Use plural nouns: `/policies`, `/claims`, `/agents`
- Hierarchical resources: `/policies/{id}/riders`, `/claims/{id}/documents`
- Actions as sub-resources: `/policies/{id}/activate`, `/claims/{id}/approve`

### 2. HTTP Methods
- **GET**: Retrieve resources (idempotent, safe)
- **POST**: Create resources, trigger actions (non-idempotent)
- **PUT**: Full update (idempotent)
- **PATCH**: Partial update (idempotent)
- **DELETE**: Remove resources (idempotent)

### 3. Status Codes
- **200 OK**: Successful GET, PUT, PATCH
- **201 Created**: Successful POST (resource creation)
- **202 Accepted**: Async operation initiated
- **204 No Content**: Successful DELETE
- **400 Bad Request**: Invalid input
- **401 Unauthorized**: Missing/invalid authentication
- **403 Forbidden**: Insufficient permissions
- **404 Not Found**: Resource doesn't exist
- **409 Conflict**: Resource conflict (duplicate, version mismatch)
- **422 Unprocessable Entity**: Validation errors
- **429 Too Many Requests**: Rate limit exceeded
- **500 Internal Server Error**: Server error
- **503 Service Unavailable**: Service down/overloaded

### 4. Pagination
```json
{
  "data": [...],
  "pagination": {
    "page": 2,
    "limit": 20,
    "total_count": 157,
    "total_pages": 8,
    "has_next": true,
    "has_previous": true
  },
  "links": {
    "first": "/policies?page=1&limit=20",
    "previous": "/policies?page=1&limit=20",
    "next": "/policies?page=3&limit=20",
    "last": "/policies?page=8&limit=20"
  }
}
```

### 5. Filtering & Sorting
```
GET /policies?status=ACTIVE&customer_id=123&sort_by=created_at&order=desc
```

### 6. Idempotency
```http
POST /policies
Idempotency-Key: 550e8400-e29b-41d4-a716-446655440000
```

### 7. Versioning
- URL: `/v1/policies`, `/v2/policies`
- Header: `API-Version: 1.0`
- Content negotiation: `Accept: application/vnd.insurance.v1+json`

### 8. Error Responses
```json
{
  "error": {
    "code": "VALIDATION_ERROR",
    "message": "Invalid request parameters",
    "details": [
      {
        "field": "sum_assured",
        "message": "Must be at least 100000"
      }
    ],
    "request_id": "req_abc123",
    "timestamp": "2024-01-15T10:30:00Z",
    "documentation_url": "https://docs.insurance.com/errors/VALIDATION_ERROR"
  }
}
```

## Rate Limiting

### Strategy
- Per user/API key
- Sliding window algorithm
- Different limits for different endpoints

### Headers
```http
X-RateLimit-Limit: 1000
X-RateLimit-Remaining: 742
X-RateLimit-Reset: 1605042600
Retry-After: 3600
```

## Authentication & Authorization

### JWT Token
```http
Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...
```

### Claims
```json
{
  "sub": "user_123",
  "role": "agent",
  "permissions": ["policy:read", "policy:create"],
  "exp": 1605042600
}
```

## API Documentation

Include for each endpoint:
1. **Summary**: Brief description
2. **Parameters**: Query, path, header, body
3. **Request examples**: Multiple scenarios
4. **Response examples**: Success and error cases
5. **Error codes**: Possible error responses
6. **Rate limits**: Endpoint-specific limits
7. **Authorization**: Required permissions

## Related Skills

- **insurance-analyst**: Provides business rules for API design
- **insurance-architect**: Defines service boundaries and communication patterns
- **insurance-api-flow-designer**: Maps user journeys to API sequences
- **insurance-database-analyst**: Database models inform API data structures
- **insurance-implementation-generator**: Generates code from API specs

## Best Practices

1. **Consistency**: Use consistent naming, patterns, error formats
2. **Documentation**: Comprehensive OpenAPI specs with examples
3. **Versioning**: Plan for evolution, don't break existing clients
4. **Security**: Authentication, authorization, input validation, rate limiting
5. **Performance**: Pagination, caching, efficient queries
6. **Observability**: Request IDs, structured logging, metrics
7. **Idempotency**: Critical for payment, state-changing operations
8. **Error Handling**: Clear, actionable error messages
9. **Testing**: Generate client SDKs, test with actual specs

## Example Usage

**Prompt**:
```
Use $insurance-api-designer to create OpenAPI 3.0 specification 
for Claim Service APIs including submit claim, upload documents, 
get claim status, approve/reject claim, and list claims with filtering.
```

**Output**:
- Complete OpenAPI 3.0 YAML file
- Request/response schemas
- Error response definitions
- Examples for each endpoint
- Security definitions
- Event schemas for claim.submitted, claim.approved events
