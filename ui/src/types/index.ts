// Spec types
export type SpecMode = 'standard' | 'ai' | 'proxy';
export type ResponseOrigin = 'manual' | 'proxy' | 'ai';
export type ResponseTier = 'configured' | 'recorded' | 'fallback';

export interface AIStatus {
    configured: boolean;
    provider: string;
    model?: string;
}

export interface Spec {
    id: string;
    name: string;
    version: string;
    description: string;
    content?: string;
    basePath: string;
    enabled: boolean;
    tracing: boolean;
    useExampleFallback: boolean;
    enabledTags?: string[];
    signatureHeaders?: string[];
    mode: SpecMode;
    backendUri: string;
    proxyMode: boolean;
    modePolicy: ModePolicy;
    createdAt: string;
    updatedAt: string;
    operationCount?: number;
    /** Operations removed from the content whose configuration was kept. Never routed. */
    orphanedOperations?: OrphanedOperation[];
    /** The content the last re-import replaced (not in the spec list), and when. */
    previousContent?: string;
    previousContentAt?: string | null;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface OrphanedOperation {
    /** The operation ID the configuration still points at. */
    id: string;
    method: string;
    path: string;
    operationId?: string;
    summary?: string;
    orphanedAt: string;
}

// Spec re-import types

export type ReimportKind = 'unchanged' | 'modified' | 'renamed' | 'restored' | 'added' | 'removed';
export type ReimportHow = 'exact' | 'param-rename' | 'operation-id' | 'manual';

export interface ReimportRef {
    id: string;
    method: string;
    path: string;
    operationId?: string;
    summary?: string;
    /** An orphaned operation of the spec, not one in the content. */
    orphan?: boolean;
}

export interface ReimportAttached {
    responses: number;
    scriptBindings: number;
    collectionMappings: number;
    validationRules: number;
    stateMachineBindings?: number;
    signatureConfig: boolean;
    recordedResponses: number;
}

export interface ReimportEntry {
    kind: ReimportKind;
    how?: ReimportHow;
    old?: ReimportRef;
    new?: ReimportRef;
    changes?: string[];
    paramRenames?: Record<string, string>;
    attached?: ReimportAttached;
}

export interface ReimportAmbiguity {
    by: ReimportHow;
    old: ReimportRef[];
    new: ReimportRef[];
}

export interface ReimportSummary {
    unchanged: number;
    modified: number;
    renamed: number;
    restored: number;
    added: number;
    removed: number;
    ambiguous: number;
}

export interface ReimportPreview {
    specId: string;
    rev: number;
    planHash: string;
    info: { oldTitle: string; newTitle: string; oldVersion: string; newVersion: string; titleChanged: boolean };
    summary: ReimportSummary;
    operations: ReimportEntry[];
    ambiguous: ReimportAmbiguity[];
    keptOrphans: ReimportRef[];
    /** What removedPolicy "delete" would delete. */
    lost: ReimportAttached;
    /** What the change may break. They never block it. */
    warnings: ReimportWarning[];
}

export type ReimportWarningKind =
    | 'staleParamRef'
    | 'removedInput'
    | 'recordedPathChanged'
    | 'statusCodeRemoved'
    | 'serverUrlChanged';

export interface ReimportConfigRef {
    type:
        | 'responseCondition'
        | 'responseTemplate'
        | 'collectionResponse'
        | 'collectionMapping'
        | 'validationRule'
        | 'signatureConfig'
        | 'modePolicy'
        | 'recordedResponse';
    id: string;
    name?: string;
    /** The response a response-level mapping belongs to. */
    responseId?: string;
    /** Spec-level configuration, shared by every operation; never rewritten. */
    spec?: boolean;
}

export interface ReimportWarning {
    /** "METHOD path" in the new content; absent for a spec-wide warning. */
    operation?: string;
    /** The ID of that operation. */
    newId?: string;
    kind: ReimportWarningKind;
    message: string;
    source?: 'path' | 'query' | 'header' | 'body';
    param?: string;
    renamedTo?: string;
    refs?: ReimportConfigRef[];
}

export interface ReimportRename {
    fromId: string;
    toMethod: string;
    toPath: string;
}

export interface ReimportOverrides {
    renames?: ReimportRename[];
    rejectRenames?: string[];
}

export interface ReimportRequest extends ReimportOverrides {
    content: string;
    planHash?: string;
    removedPolicy?: 'orphan' | 'delete';
    updateInfo?: boolean;
    /** Rename path-param references on operations whose params were renamed. */
    rewritePathParams?: boolean;
}

export interface OrphanDetail {
    orphan: OrphanedOperation;
    specId: string;
    rev: number;
    attached: ReimportAttached;
    responses: ResponseConfig[];
    scriptBindings: unknown[];
    collectionMappings: unknown[];
    validationRules: unknown[];
    stateMachineBindings?: unknown[];
}

export interface SpecInput {
    name?: string;
    content: string;
    basePath: string;
    description?: string;
}

// Operation types
export interface Operation {
    id: string;
    specId: string;
    method: string;
    path: string;
    fullPath: string;
    operationId: string;
    summary: string;
    description: string;
    tags: string[];
    responses?: ResponseConfig[];
    exampleResponse?: ExampleResponse;
    signatureConfig?: SignatureConfig | null;
    declaredPathParams?: string[];
    declaredQueryParams?: string[];
    declaredHeaderParams?: string[];
    declaredBodyFields?: string[];
    hasRequestBody?: boolean;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface ConditionalModeConfig {
    enabled: boolean;
    disableRecording?: boolean;
    conditions: Condition[];
    conditionTree?: ConditionNode;
}

export interface ModePolicy {
    configured?: boolean;
    ai: ConditionalModeConfig;
    proxy: ConditionalModeConfig;
}

export type AIScenarioKind = 'success' | 'error';

export interface AIScenario {
    id: string;
    name: string;
    description: string;
    responseKind: AIScenarioKind;
    statusCode: number;
    count: number;
    instructions: string;
    enabled: boolean;
    createdAt: string;
    updatedAt: string;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

// SignatureConfig controls which request parts contribute to the signature hash
export interface SignatureConfig {
    // Specific path parameter names to include. Empty = include ALL.
    pathParams: string[];
    // Specific query parameter names to include. Empty = include ALL.
    queryParams: string[];
    // Whether the header list explicitly overrides default declared/spec headers.
    headersConfigured?: boolean;
    // Specific header names to include. Empty + headersConfigured=true = include NONE.
    headers: string[];
    // Whether the request body contributes to the signature. Null/undefined = use default.
    includeBody?: boolean | null;
    // Specific gjson paths within the body to include. Empty + includeBody = full body.
    bodyJsonPaths: string[];
}

export interface SignatureAvailableInputs {
    pathParams: string[];
    queryParams: string[];
    headerParams: string[];
    bodyFields: string[];
    hasBody: boolean;
}

export interface SignatureConfigResponse {
    signatureConfig: SignatureConfig | null;
    defaultSignatureConfig: SignatureConfig;
    effectiveSignatureConfig: SignatureConfig;
    availableInputs: SignatureAvailableInputs;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface ExampleResponse {
    statusCode: number;
    headers?: Record<string, string>;
    body: string;
}

export interface SpecExample {
    statusCode: number;
    description: string;
    contentType: string;
    bodyExample: string;
    schemaHint: string;
    exampleName?: string;
    exampleSummary?: string;
}

export interface OperationSummary {
    id: string;
    specId: string;
    method: string;
    path: string;
    fullPath: string;
    operationId: string;
    summary: string;
    responseCount: number;
    hasExampleResponse: boolean;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

// Response config types
export interface ResponseConfig {
    id: string;
    operationId: string;
    name: string;
    description: string;
    tag?: string;
    priority: number;
    conditions: Condition[];
    conditionTree?: ConditionNode;
    statusCode: number;
    headers: Record<string, string>;
    body: string;
    delay: number;
    enabled: boolean;
    recorded: boolean;
    origin: ResponseOrigin;
    kind?: ResponseKind;
    collectionResponse?: CollectionResponseConfig | null;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface ResponseConfigInput {
    name: string;
    description?: string;
    tag?: string;
    priority: number;
    conditions: Condition[];
    conditionTree?: ConditionNode;
    statusCode: number;
    headers: Record<string, string>;
    body: string;
    delay?: number;
    enabled: boolean;
    kind?: ResponseKind;
    collectionResponse?: CollectionResponseConfig | null;
    /** The rev of the record being edited, for updates; omit on create. */
    rev?: number
}

// ---- Collection Responses ----

export type ResponseKind = 'manual' | 'collection';
export type RootKind = 'object' | 'array';
export type QueryMode = 'find-one' | 'find-many';
export type ValueSource = 'document' | 'mapper' | 'primary' | 'path' | 'query' | 'header' | 'body' | 'literal';

export interface ValueBinding {
    skipWhenMissing?: boolean;
    defaultValue?: unknown;
    source: ValueSource | '';
    key?: string;
    /** JSON-typed literal value (any JSON value) — used only when source === 'literal'. */
    value?: unknown;
}

export interface CollectionFilter {
    targetPath: string;
    value: ValueBinding;
}

export interface CollectionQuery {
    collectionName: string;
    filterRules?: CollectionFilter[];
}

export interface PrimaryResponseMapper extends CollectionQuery {
    mode?: 'find-one' | 'find-many' | 'insert' | 'update' | 'upsert';
    dataRules?: CollectionFilter[];
}

export interface NamedQuery extends CollectionQuery {
    outputKey: string;
    mode: CollectionOpType;
    dataRules?: CollectionFilter[];
}

export interface FieldOverride {
    targetPath: string;
    value: ValueBinding;
}

export interface CollectionResponseConfig {
    primary: PrimaryResponseMapper;
    additionalMappers?: NamedQuery[];
    overrides?: FieldOverride[];
    templateRef?: string;
    rootKind?: RootKind;
    matchOnEmpty?: boolean;
    fallbackToExample?: boolean;
}

export interface CollectionResponsePreviewRequest {
    statusCode: number;
    collectionResponse: CollectionResponseConfig;
    request: {
        pathParams?: Record<string, string>;
        queryParams?: Record<string, string[]>;
        headers?: Record<string, string[]>;
        body?: string;
    };
}

export interface CollectionResponsePreviewResult {
    rootKind: RootKind;
    templateSource: 'example' | 'schema' | 'identity' | string;
    matched: boolean;
    recordCount: number;
    filter?: Record<string, unknown>;
    body?: string;
    warnings?: string[];
}

export interface Tag {
    name: string;
    description?: string;
    createdAt?: string;
    updatedAt?: string;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

// ---- Validation Rules ----

export interface ConditionNode {
    condition?: Condition;
    operator?: 'AND' | 'OR' | 'NOT';
    children?: ConditionNode[];
}

export interface ValidationRule {
    id: string;
    specId?: string;
    operationId?: string;
    name: string;
    description?: string;
    order: number;
    enabled: boolean;
    conditionTree?: ConditionNode;
    onSuccess?: Record<string, string>;
    onFailure?: Record<string, string>;
    createdAt: string;
    updatedAt: string;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface ValidationInput {
    name: string;
    description?: string;
    order: number;
    enabled: boolean;
    conditionTree?: ConditionNode;
    onSuccess?: Record<string, string>;
    onFailure?: Record<string, string>;
    /** The rev of the record being edited, for updates; omit on create. */
    rev?: number
}

export interface ValidationTrace {
    ruleId: string;
    ruleName: string;
    scope: 'spec' | 'operation';
    status: 'pass' | 'fail';
    properties?: Record<string, string>;
    durationMs: number;
}

// Condition types
export interface Condition {
    source: 'path' | 'query' | 'header' | 'body' | 'signature' | 'script' | 'validation' | 'collection' | 'state'
        // Guard sources, only inside a state machine transition's guard
        | 'event' | 'attribute' | 'instance';
    key: string;
    operator: ConditionOperator;
    value: string;
    /** Optional Go time layout hint for date operators (e.g. "2006-01-02"). Auto-detected when absent. */
    format?: string;
    /** When true, the condition result is inverted. */
    negate?: boolean;
}

export type ConditionOperator =
    | 'eq' | 'contains'
    | 'regex' | 'exists'
    | 'gt' | 'lt' | 'gte' | 'lte'
    | 'startsWith' | 'endsWith'
    // Date operators — value accepts date literals or dynamic tokens:
    // now, today, yesterday, tomorrow, now+Nd, now-Nd, now+Nh, now-Nh, now+Nm, now-Nm
    | 'dateEq' | 'dateBefore' | 'dateAfter' | 'dateLte' | 'dateGte'
    | 'dateInPast' | 'dateInFuture' | 'dateToday'
    | 'dateBetween'; // value = "<from>,<to>"

/** Deprecated operators kept for backward compat — normalised client-side */
export type DeprecatedConditionOperator = 'ne' | 'notContains' | 'notExists';

export interface RegexPatternToken {
    token: string;
    description: string;
    pattern: string;
}

// Pipeline trace types
export type PipelineTraceItemType = 'script' | 'validation' | 'collection' | 'state'

export interface PipelineTraceItem {
    type: PipelineTraceItemType
    script?: ScriptTrace
    validation?: ValidationTrace
    collection?: CollectionTrace
    /** A state machine binding; trace.stateMachines has it too. */
    state?: StateMachineTrace
    aborted?: boolean
}

// Trace types
export interface SchemaIssue {
    in: 'request' | 'response';
    location?: string;
    message: string;
}

export interface SchemaCheck {
    request: boolean;
    response: boolean;
    issues: SchemaIssue[] | null;
    error?: string;
}

export interface Trace {
    id: string;
    specId: string;
    specName: string;
    operationId: string;
    operationPath: string;
    timestamp: string;
    duration: number;
    request: TraceRequest;
    response: TraceResponse;
    matchedConfigId?: string;
    matchedConfig?: string;
    matchedConfigOrigin?: ResponseOrigin;
    mode?: SpecMode;
    responseSource?: 'config' | 'example' | 'ai' | 'proxy';
    responseTier?: ResponseTier;
    aiSkippedReason?: string;
    proxySkippedReason?: string;
    aiScenarioRequested?: string;
    aiScenarioApplied?: string;
    // Proxy recording fields
    proxyMode?: boolean;
    signature?: string;
    backendUri?: string;
    // Phase 1: script traces
    scripts?: ScriptTrace[];
    // Phase 2: session trace
    session?: SessionTrace;
    // Collection mapping traces
    collections?: CollectionTrace[];
    collectionResponseAttempts?: { responseConfigId: string; responseConfigName: string; collectionName: string; mode: CollectionOpType | ""; queryExecuted?: boolean; reason?: string; durationMs?: number; filter?: Record<string, unknown>; matched: boolean; recordCount: number; error?: string }[];
    collectionResponseRender?: {
        fieldMappings?: { targetPath: string; source: string; key: string }[];
        templateRef?: string;
        error?: string;
        templateStatusCode?: number;
        templateSource?: string;
        primaryMapper?: CollectionTrace;
        additionalMappers?: CollectionTrace[];
        warnings?: string[];
    };
    // Validation rule traces
    validations?: ValidationTrace[];
    // Request and response checked against the spec (traced specs only)
    schemaCheck?: SchemaCheck;
    // Unified pipeline execution timeline (spec → operation → response)
    pipeline?: PipelineTraceItem[];
    // State machine bindings that ran
    stateMachines?: StateMachineTrace[];
}

export interface TraceRequest {
    method: string;
    url: string;
    path: string;
    query: Record<string, string[]>;
    headers: Record<string, string[]>;
    body: string;
}

export interface TraceResponse {
    statusCode: number;
    headers: Record<string, string[]>;
    body: string;
}

// Statistics types
export interface GlobalStats {
    totalRequests: number;
    totalErrors: number;
    activeSpecs: number;
    totalOperations: number;
    avgResponseTimeMs: number;
    requestsPerSecond: number;
    startTime: string;
    uptime: string;
    topOperations: OperationStat[];
    recentErrors: ErrorStat[];
    requestsByHour: HourlyStat[];
}

export interface SpecStats {
    specId: string;
    specName: string;
    totalRequests: number;
    totalErrors: number;
    avgResponseTimeMs: number;
    operations: OperationStat[];
}

export interface OperationStat {
    operationId: string;
    specId: string;
    method: string;
    path: string;
    totalRequests: number;
    totalErrors: number;
    avgResponseTimeMs: number;
    minResponseTimeMs: number;
    maxResponseTimeMs: number;
    lastRequestTime?: string;
}

export interface ErrorStat {
    timestamp: string;
    specId: string;
    operationId: string;
    path: string;
    method: string;
    statusCode: number;
    error: string;
}

export interface HourlyStat {
    hour: string;
    requests: number;
    errors: number;
}

// Branding configuration returned by /_api/branding
export interface Branding {
    appTitle: string;
    appSubtitle: string;
}

// ---- Scripting Phase 1 ----

export interface Script {
    id: string;
    name: string;
    description: string;
    timeout: number;
    enabled: boolean;
    createdAt: string;
    updatedAt: string;
    source?: string; // Included only in GET /:id, absent in list
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface ScriptInput {
    name: string;
    description: string;
    source: string;
    timeout: number;
    enabled: boolean;
    /** The rev of the record being edited, for updates; omit on create. */
    rev?: number
}

export interface ScriptBinding {
    id: string;
    specId?: string;
    operationId?: string;
    responseConfigId?: string;
    scriptId: string;
    scriptName?: string;
    outputKey: string;
    order: number;
    enabled: boolean;
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface ScriptBindingInput {
    scriptId: string;
    outputKey: string;
    order: number;
    enabled: boolean;
    /** The rev of the record being edited, for updates; omit on create. */
    rev?: number
}

export interface ScriptTrace {
    bindingId: string;
    scriptId: string;
    scriptName: string;
    outputKey: string;
    scope?: string;
    durationMs: number;
    output?: unknown;
    error?: string;
    logs?: string[];
}

// ---- Scripting Phase 2 — Session Store ----

export interface StoreEntry {
    key: string;
    value: unknown;
    createdAt: string;
    updatedAt: string;
}

export interface StoreEntryInput {
    value: unknown;
}

export interface CollectionInfo {
    name: string;
    count: number;
}

export type CollectionDocument = Record<string, unknown>;

export interface SessionInfo {
    id: string;
    createdAt: string;
    lastActive: string;
    entryCount: number;
    storeSnapshot?: Record<string, unknown>;
}

export interface CollectionEvent {
    op: 'insert' | 'update' | 'upsert' | 'delete' | 'clear';
    filter?: Record<string, unknown>;
    data?: Record<string, unknown>;
}

export interface SessionListResponse {
    sessions: SessionInfo[];
    count: number;
}

export interface StoreAccessEvent {
    op: string;
    key?: string;
    value?: unknown;
}

export interface SessionTrace {
    id: string;
    isNew: boolean;
    storeAccess?: StoreAccessEvent[];
}

// ---- Collection Mappings ----

export type CollectionOpType = 'insert' | 'find-one' | 'find-many' | 'update' | 'upsert' | 'delete'

export interface FieldMappingRule {
    skipWhenMissing?: boolean
    defaultValue?: string
    targetField: string
    // script, collection and validation: only in state machine bindings,
    // which run after those steps.
    sourceType: 'path' | 'query' | 'header' | 'body' | 'session' | 'store' | 'literal' | 'script' | 'collection' | 'validation'
    sourceKey: string
}

export interface CollectionMapping {
    id: string
    specId?: string
    operationId?: string
    responseConfigId?: string
    collectionName: string
    name?: string
    operation: CollectionOpType
    filterRules: FieldMappingRule[]
    dataRules: FieldMappingRule[]
    outputKey: string
    order: number
    enabled: boolean
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface CollectionMappingInput {
    collectionName: string
    name?: string
    operation: CollectionOpType
    filterRules: FieldMappingRule[]
    dataRules: FieldMappingRule[]
    outputKey: string
    order: number
    enabled: boolean
    /** The rev of the record being edited, for updates; omit on create. */
    rev?: number
}

export interface CollectionTrace {
    filter?: Record<string, unknown>
    data?: Record<string, unknown>
    result?: unknown
    mappingId: string
    mappingName: string
    collectionName: string
    operation: CollectionOpType
    outputKey: string
    scope?: string
    durationMs: number
    recordCount: number
    error?: string
}

// ---- Archives ----

export interface ArchiveCounts {
    specs: number;
    responses: number;
    scripts: number;
    tags: number;
    storeEntries: number;
    collections?: number;
    /** Instances of global state machines (session instances are not archived). */
    stateInstances?: number;
    /** Catalog records of every kind (spec, response, script_binding, …). */
    records?: Record<string, number>;
}

export interface ArchiveMeta {
    id: string;
    filename: string;
    label: string;
    createdAt: string;
    sizeBytes: number;
    appVersion: string;
    counts: ArchiveCounts;
}

// ---- Pipeline ----

export type PipelineStepType = 'script' | 'validation' | 'collection' | 'state'

export interface PipelineStep {
    type: PipelineStepType
    order: number
    script?: ScriptBinding
    validation?: ValidationRule
    collection?: CollectionMapping
    state?: StateMachineBinding
}

export interface PipelineReorderItem {
    type: PipelineStepType
    id: string
}

export type PipelineScope = 'spec' | 'operation' | 'response'

export interface RestoreError {
    path: string;
    message: string;
}

export interface RestoreResult {
    created: Record<string, number>;
    updated: Record<string, number>;
    wipedFirst: boolean;
    errors?: RestoreError[];
}

export interface RestoreResponse {
    backupCreated?: ArchiveMeta;
    result: RestoreResult;
}

// ---- State machines ----

export type MachineVisibility = 'session' | 'global'
export type MachineOnMissing = 'create' | 'reject'
export type MachineAttrType = 'string' | 'number' | 'boolean'
export type MachineAttrValue = string | number | boolean | null

export interface NodeLayout {
    x: number
    y: number
}

export interface MachineState {
    name: string
    description?: string
    final?: boolean
    /** Where the designer draws the state; the engine ignores it. */
    layout?: NodeLayout
}

export interface MachineAttribute {
    name: string
    type: MachineAttrType
    /** Read when the attribute has no stored value. */
    default?: MachineAttrValue
}

export type StoreOp = 'set' | 'unset' | 'increment'
export type StoreFrom = 'event' | 'attribute' | 'literal' | 'meta'
export const STORE_META_KEYS = ['now', 'event', 'previousState', 'key', 'idempotencyKey'] as const

export interface StoreRule {
    op: StoreOp
    attribute: string
    from?: StoreFrom
    key?: string
    value?: MachineAttrValue
    /** Reject the event when the event attribute it reads is missing. */
    required?: boolean
}

export interface MachineTransition {
    id: string
    description?: string
    /** The event name, or "*" for every event; empty for a timed transition. */
    event: string
    /**
     * Makes the transition timed: taken on its own once the instance has been
     * in a source state this long (a duration such as "30s", "5m" or "1h30m").
     */
    after?: string
    /** Source states, or ["*"] for every state that is not final. */
    from: string[]
    to: string
    guard?: ConditionNode
    store?: StoreRule[]
}

export interface StateMachine {
    id: string
    specId: string
    name: string
    description?: string
    enabled: boolean
    visibility: MachineVisibility
    onMissingInstance: MachineOnMissing
    initialState: string
    states: MachineState[]
    attributes: MachineAttribute[]
    transitions: MachineTransition[]
    /** Revision; send it back on update and delete so a stale write gets a 409. */
    rev?: number
}

export interface LintProblem {
    severity: 'error' | 'warning'
    code: string
    message: string
    state?: string
    transition?: string
    attribute?: string
}

export interface LintResult {
    valid: boolean
    problems: LintProblem[]
    machine: StateMachine
}

export type StateBindingMode = 'event' | 'query'

export interface StateMachineBinding {
    id: string
    specId?: string
    operationId?: string
    responseConfigId?: string
    machineId: string
    name: string
    outputKey: string
    mode: StateBindingMode
    event?: FieldMappingRule
    instanceKey: FieldMappingRule
    idempotencyKey?: FieldMappingRule
    attributes?: FieldMappingRule[]
    when?: ConditionNode
    order: number
    enabled: boolean
    rev?: number
}

export type StateBindingInput = Omit<StateMachineBinding, 'id' | 'specId' | 'operationId' | 'responseConfigId'>

export interface StateHistoryEntry {
    at: string
    event: string
    transition: string
    from: string
    to: string
}

export interface StateInstance {
    key: string
    /** "global" or "session:<id>". */
    scope?: string
    state: string
    attributes: Record<string, MachineAttrValue>
    version: number
    eventCount: number
    history: StateHistoryEntry[]
    /** The machine no longer has this state. */
    unknownState?: boolean
    createdAt: string
    updatedAt: string
    expiresAt?: string
    /** When the instance entered its state: timed transitions count from here. */
    stateSince?: string
}

export interface StateInstancePage {
    instances: StateInstance[]
    nextCursor: string
}

export interface StateSummary {
    counts: Record<string, number>
    total: number
}

export type StateResultStatus = 'applied' | 'duplicate' | 'rejected' | 'found' | 'not_found' | 'skipped' | 'error'

export interface StateCandidate {
    transition: string
    to: string
    guardHeld: boolean
}

/** The result of an event or a query, as templates see it, plus the candidates tried. */
export interface StateResult {
    _status: StateResultStatus
    reason: string
    detail: string
    /** Empty when it does not apply. */
    state: string
    previousState: string
    event: string
    transition: string
    created: boolean
    key: string
    version: number
    eventCount: number
    attributes: Record<string, MachineAttrValue>
    candidates: StateCandidate[]
}

export interface StateEventInput {
    event: string
    attributes?: Record<string, unknown>
    idempotencyKey?: string
}

/** One step to simulate: an event, or time passing (a duration such as "30s"). */
export type SimulateInput = StateEventInput | { wait: string }

export interface SimulateRequest {
    machine?: StateMachine
    machineId?: string
    start?: { state: string; attributes?: Record<string, unknown>; eventCount?: number }
    key?: string
    events: SimulateInput[]
}

/** A timed transition taken in a step. */
export interface TimedStep {
    transition: string
    from: string
    to: string
    at: string
}

export interface SimulateStep {
    event: string
    /** Set for a wait. */
    wait?: string
    result: StateResult
    instance: StateInstance | null
    /** Timed transitions taken in the step. */
    timed?: TimedStep[]
}

export interface SimulateResponse {
    steps: SimulateStep[]
    problems: LintProblem[]
}

export interface StateTraceCandidate {
    transition: string
    to: string
    guardHeld: boolean
}

export interface StateMachineTrace {
    bindingId: string
    bindingName?: string
    machineId: string
    machineName?: string
    outputKey: string
    scope: 'spec' | 'operation' | 'response'
    mode: StateBindingMode
    instanceScope?: string
    instanceKey?: string
    event?: string
    eventAttributes?: string[]
    status: StateResultStatus
    reason?: string
    detail?: string
    previousState?: string
    state?: string
    transition?: string
    created?: boolean
    version?: number
    candidates?: StateTraceCandidate[]
    missing?: string
    durationMs: number
}
