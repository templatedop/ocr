---
name: Insurance Architect
description: Design microservice architecture for insurance systems with service boundaries, inter-service communication, event-driven patterns, and technology stack recommendations
---

# Insurance Architect Skill

## Purpose
Design comprehensive microservice architecture for insurance systems, defining service boundaries, inter-service communication patterns, event-driven workflows, and technology stack based on business requirements extracted from SRS documents.

## When to Use
- Designing microservice boundaries from business requirements
- Segregating business requirements into services
- Creating system architecture diagrams (C4 model)
- Defining inter-service communication patterns
- API gateway design
- Event-driven architecture planning
- Technology stack selection
- Creating Architecture Decision Records (ADRs)

## Key Capabilities

### 1. Microservice Boundary Identification
Based on:
- Domain-Driven Design (DDD) bounded contexts
- Business capability alignment
- Data ownership and autonomy
- Team structure (Conway's Law)
- Transaction boundaries
- Change frequency and deployment independence

### 2. Service Communication Patterns
- **Synchronous**: REST APIs, gRPC
- **Asynchronous**: Event streaming (Kafka), Message queues
- **Orchestration**: Temporal workflows for long-running processes
- **Choreography**: Event-driven collaboration

### 3. Architecture Styles
- Microservices with API Gateway
- Event-Driven Architecture (EDA)
- CQRS (Command Query Responsibility Segregation)
- Saga patterns for distributed transactions
- Database per service pattern

### 4. Technology Stack Recommendations
- **Backend**: Go, Node.js, Java
- **Databases**: PostgreSQL, MongoDB, Redis
- **Messaging**: Kafka, RabbitMQ, NATS
- **Orchestration**: Temporal, Camunda
- **API Gateway**: Kong, Traefik, NGINX
- **Observability**: Prometheus, Grafana, Jaeger

## Output Format

### Architecture Document
```markdown
# System Architecture - [Project Name]

## Executive Summary
High-level overview of the architecture, key decisions, and rationale.

## Architecture Principles
1. Service autonomy and loose coupling
2. Database per service
3. Event-driven communication for cross-service workflows
4. API-first design
5. Observability built-in

## System Context (C4 Level 1)

```mermaid
C4Context
    System_Boundary(insurance, "Insurance Platform") {
        System(web, "Web Portal")
        System(mobile, "Mobile App")
    }
    System_Ext(payment, "Payment Gateway")
    System_Ext(kyc, "KYC Service")
    System_Ext(email, "Email Service")
```

## Container Diagram (C4 Level 2)

```mermaid
C4Container
    Container(api_gateway, "API Gateway", "Kong", "Routes requests")
    Container(policy_svc, "Policy Service", "Go", "Policy management")
    Container(claim_svc, "Claims Service", "Go", "Claims processing")
    Container(agent_svc, "Agent Service", "Go", "Agent & commission")
    Container(billing_svc, "Billing Service", "Go", "Premium & payments")
    ContainerDb(policy_db, "Policy DB", "PostgreSQL")
    ContainerDb(claim_db, "Claims DB", "PostgreSQL")
    Container(kafka, "Event Bus", "Kafka", "Async messaging")
    Container(temporal, "Workflow Engine", "Temporal", "Orchestration")
```

## Microservices

### Service: [Name]
**Responsibility**: Single-line service purpose
**Domain**: [Business domain]
**Team**: [Owning team]

**Business Capabilities**:
- Capability 1
- Capability 2

**Entities Owned**:
- Entity1 (master data owner)
- Entity2

**Business Rules**:
- BR-[ID]: [Rule name]
- BR-[ID]: [Rule name]

**APIs Exposed**:
- POST /api/v1/[resource] - [Purpose]
- GET /api/v1/[resource]/{id}
- PUT /api/v1/[resource]/{id}

**Events Published**:
- [EventName] - Published when [trigger]

**Events Consumed**:
- [EventName] - Triggers [action]

**Dependencies** (Synchronous):
- [ServiceName] - For [purpose]

**Technology Stack**:
- Language: Go
- Database: PostgreSQL
- Cache: Redis
- Messaging: Kafka

**Deployment**:
- Replicas: 3
- Resource: 2 CPU, 4GB RAM
- Autoscaling: Based on request rate

## Service Communication

### Synchronous (Request-Response)
Used for:
- Real-time queries (Get policy details)
- Transactional operations requiring immediate confirmation
- User-facing operations with low latency requirements

**Pattern**: API Gateway → Service (REST/gRPC)

### Asynchronous (Event-Driven)
Used for:
- Cross-service workflows (Policy issued → Generate welcome email)
- Data synchronization (Policy updated → Update reporting DB)
- Long-running processes (Claim investigation)

**Pattern**: Service → Event Bus → Subscribing Services

### Orchestration (Temporal Workflows)
Used for:
- Multi-step business processes with compensation
- Long-running processes (Policy lifecycle, claims processing)
- Processes requiring human intervention
- Complex state management

**Pattern**: Temporal Workflow orchestrates activities across services

## Inter-Service Workflows

### Workflow: [Name]
**Trigger**: [Event or API call]
**Services Involved**: [List]
**Pattern**: Orchestration / Choreography

```mermaid
sequenceDiagram
    participant Client
    participant APIGateway
    participant ServiceA
    participant ServiceB
    participant EventBus
    participant Temporal
    
    Client->>APIGateway: POST /resource
    APIGateway->>ServiceA: Create resource
    ServiceA->>EventBus: Publish ResourceCreated
    EventBus->>ServiceB: Consume event
    ServiceB->>Temporal: Start workflow
```

**Compensation Logic**: How to rollback if steps fail

## Data Architecture

### Database per Service
Each microservice owns its data:
- Policy Service → policy_db
- Claims Service → claims_db
- Agent Service → agent_db

**No direct database access between services**

### Data Consistency Patterns

**Strong Consistency**:
- Within service boundaries
- Single database transactions

**Eventual Consistency**:
- Cross-service data synchronization
- Event-driven updates
- CQRS for read models

### Data Sharing Strategies

**Anti-pattern**: Direct database access ❌
**Patterns**:
1. **API Calls**: Service B calls Service A's API
2. **Event Streaming**: Service A publishes change events
3. **Data Replication**: Service B maintains read-only copy
4. **Shared Reference Data**: Common lookup tables via separate service

## Saga Patterns (Distributed Transactions)

### Pattern: Orchestration-Based Saga (Temporal)
For: Complex multi-service transactions with compensation

```go
func PolicyIssuanceSaga(ctx workflow.Context, req PolicyRequest) error {
    // Step 1: Create policy
    policy, err := CreatePolicy(ctx, req)
    if err != nil {
        return err
    }
    
    // Step 2: Process payment
    payment, err := ProcessPayment(ctx, policy.ID, req.PaymentInfo)
    if err != nil {
        CompensateCreatePolicy(ctx, policy.ID) // Rollback
        return err
    }
    
    // Step 3: Activate policy
    err = ActivatePolicy(ctx, policy.ID)
    if err != nil {
        CompensateProcessPayment(ctx, payment.ID) // Refund
        CompensateCreatePolicy(ctx, policy.ID)     // Rollback
        return err
    }
    
    return nil
}
```

### Pattern: Choreography-Based Saga (Event-Driven)
For: Simpler workflows with autonomous services

```
PolicyCreated event → Payment Service processes payment → PaymentSucceeded event 
→ Policy Service activates policy → PolicyActivated event → Email Service sends welcome
```

## API Gateway

**Purpose**: Single entry point for all client requests

**Responsibilities**:
- Request routing
- Authentication & authorization
- Rate limiting
- Request/response transformation
- API versioning
- Caching
- Load balancing

**Technology**: Kong / Traefik

**Configuration**:
```yaml
routes:
  - name: policy-service
    paths: ["/api/v1/policies"]
    service: policy-service
    plugins: [jwt, rate-limiting, cors]
```

## Event Bus Architecture

**Technology**: Apache Kafka

**Topics**:
- policy.created
- policy.updated
- policy.activated
- claim.submitted
- claim.approved
- payment.processed

**Patterns**:
- Event sourcing for audit trails
- CQRS for read models
- Change Data Capture (CDC) for data synchronization

## Observability

### Metrics (Prometheus)
- Request rate, latency, error rate per service
- Database connection pool stats
- Kafka lag
- Temporal workflow metrics

### Logging (Structured JSON)
- Correlation IDs across services
- Centralized logging (ELK/Loki)
- Log levels: DEBUG, INFO, WARN, ERROR

### Tracing (Jaeger)
- Distributed tracing across services
- Performance bottleneck identification
- Request flow visualization

### Health Checks
- Liveness: Is service running?
- Readiness: Is service ready to accept traffic?
- Startup: Has service completed initialization?

## Architecture Decision Records (ADRs)

### ADR-001: Database per Service Pattern
**Status**: Accepted
**Context**: Need data autonomy and independent scalability
**Decision**: Each microservice owns its database
**Consequences**: 
- ✅ Services can scale independently
- ✅ Technology diversity possible
- ❌ No cross-service joins
- ❌ Eventual consistency complexity

### ADR-002: Event-Driven Communication
**Status**: Accepted
**Context**: Need loose coupling between services
**Decision**: Use Kafka for async communication
**Consequences**:
- ✅ Services decoupled
- ✅ Event sourcing enables audit trails
- ❌ Eventual consistency
- ❌ Complex debugging

## Deployment Architecture

### Containerization
- Docker containers
- Kubernetes orchestration
- Helm charts for deployment

### Environments
- **Dev**: Single replica, minimal resources
- **Staging**: Production-like, smaller scale
- **Production**: Multi-replica, auto-scaling, multi-AZ

### CI/CD Pipeline
```
Code → Build → Unit Tests → Integration Tests → Container Image → Deploy to Env
```

## Security Architecture

### Authentication
- JWT tokens
- OAuth2 / OpenID Connect
- Service-to-service: mTLS

### Authorization
- Role-Based Access Control (RBAC)
- Policy-Based Access Control (Casbin)
- API Gateway enforces auth

### Data Security
- Encryption at rest (database)
- Encryption in transit (TLS)
- PII data masking in logs
- Secrets management (Vault)

## Scalability & Performance

### Horizontal Scaling
- Stateless services
- Load balancing
- Auto-scaling based on metrics

### Caching Strategy
- Redis for frequently accessed data
- Cache-aside pattern
- TTL-based invalidation

### Database Optimization
- Connection pooling
- Read replicas for queries
- Partitioning for large tables

## Disaster Recovery

### Backup Strategy
- Database backups: Daily full, hourly incremental
- Retention: 30 days
- Cross-region replication

### High Availability
- Multi-AZ deployment
- Database failover
- Service redundancy (3+ replicas)

## Migration Strategy

### Strangler Fig Pattern
Gradually migrate from monolith to microservices:
1. Identify bounded context
2. Build new microservice
3. Route new requests to microservice
4. Migrate existing data
5. Decommission monolith module

```
