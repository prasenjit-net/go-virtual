const API_BASE = '/_api';

import type { OrphanDetail, Operation, ReimportPreview, ReimportRequest, ReimportSummary, ResponseConfig, Spec, Tag } from '../types';

/** An error answer from the admin API. */
export class ApiError extends Error {
    readonly status: number;
    constructor(message: string, status: number) {
        super(message);
        this.name = 'ApiError';
        this.status = status;
    }
}

/**
 * A 409: the record was changed (or deleted) by someone else since this page
 * read it. `currentRev` is its revision now, when it still exists.
 */
export class ConflictError extends ApiError {
    readonly currentRev?: number;
    constructor(message: string, currentRev?: number) {
        super(message, 409);
        this.name = 'ConflictError';
        this.currentRev = currentRev;
    }
}

export function isConflictError(err: unknown): err is ConflictError {
    return err instanceof ConflictError;
}

/**
 * A 409 from a spec re-import whose plan differs from the one previewed.
 * Not a revision conflict: the caller shows `preview` for review again.
 */
export class PlanChangedError extends ApiError {
    readonly preview: ReimportPreview;
    constructor(message: string, preview: ReimportPreview) {
        super(message, 409);
        this.name = 'PlanChangedError';
        this.preview = preview;
    }
}

async function apiError(response: Response): Promise<ApiError> {
    const body = await response.json().catch(() => ({ error: response.statusText || 'Unknown error' }));
    const message: string = body.error || `HTTP ${response.status}`;
    if (response.status === 409 && body.kind === 'plan' && body.preview) {
        return new PlanChangedError(message, body.preview as ReimportPreview);
    }
    if (response.status === 409 && 'kind' in body) {
        // A revision conflict: say it plainly; the server's text names revs.
        return new ConflictError(
            'This was changed by someone else since the page loaded it, so your change was not saved. Reload to see the latest version.',
            typeof body.rev === 'number' ? body.rev : undefined,
        );
    }
    if (response.status === 409) {
        return new ConflictError(message);
    }
    return new ApiError(message, response.status);
}

async function handleResponse<T>(response: Response): Promise<T> {
    if (!response.ok) {
        throw await apiError(response);
    }
    if (response.status === 204) {
        return undefined as T;
    }
    return response.json();
}

// ── Revisions ────────────────────────────────────────────────────────────────
//
// Every record has a `rev`. Updates and deletes send the rev the page read
// (as If-Match); the server answers 409 if the record has changed since.
//
// A page often keeps showing the record it loaded while its own save is
// refetched, so it may send the rev from before that save. ownWrites
// remembers, per record, which rev each of this page's writes produced, and
// rev() moves a stale rev forward along that chain. A change made by anyone
// else is not in the chain, so it still conflicts.

const ownWrites = new Map<string, Map<number, number>>();

function recKey(kind: string, id: string) {
    return `${kind}:${id}`;
}

/**
 * The rev to send for a record the page read at `rev`. 0 in the chain means
 * a write of this page left the record without a rev (operation settings
 * that were cleared); nothing is checked then.
 */
function currentRev(key: string, rev?: number): number | undefined {
    if (!rev) return undefined;
    const chain = ownWrites.get(key);
    let r = rev;
    for (let i = 0; chain && chain.has(r) && i < 1000; i++) {
        r = chain.get(r)!;
    }
    return r || undefined;
}

function recordWrite(key: string, from: number | undefined, to: number | undefined) {
    if (!from || to === undefined || from === to) return;
    let chain = ownWrites.get(key);
    if (!chain) {
        chain = new Map();
        ownWrites.set(key, chain);
    }
    chain.set(from, to);
}

type WriteOptions<T> = {
    method: 'PUT' | 'DELETE' | 'POST';
    /** The record written: its kind and id, for the rev chain. */
    record: [kind: string, id: string];
    /** The rev the page read; omit to write without a check. */
    rev?: number;
    body?: unknown;
    /** Where the body carries the new rev when there is no ETag; defaults to `.rev`. */
    revOf?: (result: T) => number | undefined;
};

/** Sends an update or delete of one record, checked against its rev. */
async function writeRecord<T>(url: string, opts: WriteOptions<T>): Promise<T> {
    const key = recKey(...opts.record);
    // A body made by spreading a loaded record carries its rev too. Take it
    // out, so the check always goes through the rev chain and If-Match.
    let body = opts.body;
    let readRev = opts.rev;
    if (body && typeof body === 'object' && !Array.isArray(body) && 'rev' in body) {
        const { rev: bodyRev, ...rest } = body as { rev?: number };
        body = rest;
        readRev = readRev ?? bodyRev;
    }
    const rev = currentRev(key, readRev);
    const headers: Record<string, string> = {};
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (rev) headers['If-Match'] = `"${rev}"`;
    const response = await fetch(url, {
        method: opts.method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    const result = await handleResponse<T>(response);
    if (opts.method !== 'DELETE') {
        const etag = response.headers.get('ETag')?.replace(/^W\//, '').replace(/"/g, '');
        const revOf = opts.revOf ?? ((r: T) => (r as { rev?: number } | undefined)?.rev);
        recordWrite(key, rev, etag ? Number(etag) : revOf(result));
    }
    return result;
}

// Specs API
export const specsApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/specs`);
        return handleResponse<Spec[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/specs/${id}`);
        return handleResponse<Spec>(response);
    },

    create: async (data: { name?: string; content: string; basePath: string; description?: string }) => {
        const response = await fetch(`${API_BASE}/specs`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<Spec>(response);
    },

    update: async (id: string, data: Partial<Spec>, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}`, { method: 'PUT', record: ['spec', id], rev, body: data }),

    delete: async (id: string, rev?: number) =>
        writeRecord<{ message: string }>(`${API_BASE}/specs/${id}`, { method: 'DELETE', record: ['spec', id], rev }),

    /** Plans replacing the spec's content. Writes nothing. */
    previewReimport: async (id: string, body: ReimportRequest) => {
        const response = await fetch(`${API_BASE}/specs/${id}/reimport/preview`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body),
        });
        return handleResponse<ReimportPreview>(response);
    },

    /** Applies a previewed re-import. Throws PlanChangedError if the plan changed. */
    reimport: async (id: string, body: ReimportRequest, rev?: number) =>
        writeRecord<Spec & { summary: ReimportSummary; rewritten: number }>(`${API_BASE}/specs/${id}/reimport`, { method: 'POST', record: ['spec', id], rev, body }),

    getOrphan: async (id: string, orphanId: string) => {
        const response = await fetch(`${API_BASE}/specs/${id}/orphans/${orphanId}`);
        return handleResponse<OrphanDetail>(response);
    },

    reattachOrphan: async (id: string, orphanId: string, operationId: string, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/orphans/${orphanId}/reattach`, { method: 'POST', record: ['spec', id], rev, body: { operationId } }),

    deleteOrphan: async (id: string, orphanId: string, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/orphans/${orphanId}`, { method: 'DELETE', record: ['spec', id], rev }),

    enable: async (id: string, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/enable`, { method: 'PUT', record: ['spec', id], rev }),

    disable: async (id: string, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/disable`, { method: 'PUT', record: ['spec', id], rev }),

    toggleTracing: async (id: string, enabled: boolean, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/tracing`, { method: 'PUT', record: ['spec', id], rev, body: { enabled } }),

    toggleExampleFallback: async (id: string, enabled: boolean, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/example-fallback`, { method: 'PUT', record: ['spec', id], rev, body: { enabled } }),

    setBackendURI: async (id: string, backendUri: string, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/backend`, { method: 'PUT', record: ['spec', id], rev, body: { backendUri } }),

    setMode: async (id: string, mode: import('../types').SpecMode, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/mode`, { method: 'PUT', record: ['spec', id], rev, body: { mode } }),

    getModePolicy: async (id: string) => {
        const response = await fetch(`${API_BASE}/specs/${id}/mode-policy`);
        return handleResponse<{ modePolicy: import('../types').ModePolicy }>(response);
    },

    updateModePolicy: async (id: string, modePolicy: import('../types').ModePolicy, rev?: number) =>
        writeRecord<{ modePolicy: import('../types').ModePolicy }>(`${API_BASE}/specs/${id}/mode-policy`, { method: 'PUT', record: ['spec', id], rev, body: { modePolicy } }),

    toggleProxyMode: async (id: string, enabled: boolean, rev?: number) =>
        writeRecord<Spec>(`${API_BASE}/specs/${id}/proxy-mode`, { method: 'PUT', record: ['spec', id], rev, body: { enabled } }),

    getTags: async (id: string) => {
        const response = await fetch(`${API_BASE}/specs/${id}/tags`);
        return handleResponse<{ tags: string[] }>(response);
    },

    updateTags: async (id: string, tags: string[], rev?: number) =>
        writeRecord<{ tags: string[] }>(`${API_BASE}/specs/${id}/tags`, { method: 'PUT', record: ['spec', id], rev, body: { tags } }),
};

export const aiScenariosApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/ai-scenarios`);
        return handleResponse<{ scenarios: import('../types').AIScenario[] }>(response);
    },

    create: async (scenario: Partial<import('../types').AIScenario>) => {
        const response = await fetch(`${API_BASE}/ai-scenarios`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ scenario }),
        });
        return handleResponse<{ scenario: import('../types').AIScenario }>(response);
    },

    update: async (scenarioId: string, scenario: Partial<import('../types').AIScenario>, rev?: number) =>
        writeRecord<{ scenario: import('../types').AIScenario }>(`${API_BASE}/ai-scenarios/${scenarioId}`, { method: 'PUT', record: ['aiScenario', scenarioId], rev: rev ?? scenario.rev, body: { scenario: { ...scenario, rev: undefined } }, revOf: (r) => r.scenario?.rev }),

    delete: async (scenarioId: string, rev?: number) =>
        writeRecord<{ message: string }>(`${API_BASE}/ai-scenarios/${scenarioId}`, { method: 'DELETE', record: ['aiScenario', scenarioId], rev }),
};

// Tags API
export const tagsApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/tags`);
        return handleResponse<Tag[]>(response);
    },

    create: async (data: { name: string; description?: string }) => {
        const response = await fetch(`${API_BASE}/tags`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<Tag>(response);
    },

    update: async (name: string, data: { name: string; description?: string }, rev?: number) =>
        writeRecord<Tag>(`${API_BASE}/tags/${encodeURIComponent(name)}`, { method: 'PUT', record: ['tag', name], rev, body: data }),

    delete: async (name: string, rev?: number) =>
        writeRecord<{ message: string }>(`${API_BASE}/tags/${encodeURIComponent(name)}`, { method: 'DELETE', record: ['tag', name], rev }),
};

// Operations API
export const operationsApi = {
    listBySpec: async (specId: string) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/operations`);
        return handleResponse<import('../types').OperationSummary[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/operations/${id}`);
        return handleResponse<Operation>(response);
    },

    getSignatureConfig: async (id: string) => {
        const response = await fetch(`${API_BASE}/operations/${id}/signature`);
        return handleResponse<import('../types').SignatureConfigResponse>(response);
    },

    updateSignatureConfig: async (id: string, signatureConfig: import('../types').SignatureConfig | null, rev?: number) =>
        writeRecord<{ signatureConfig: import('../types').SignatureConfig | null; effectiveSignatureConfig: import('../types').SignatureConfig }>(`${API_BASE}/operations/${id}/signature`, { method: 'PUT', record: ['operation', id], rev, body: { signatureConfig } }),

    getSpecExamples: async (id: string) => {
        const response = await fetch(`${API_BASE}/operations/${id}/spec-examples`);
        return handleResponse<import('../types').SpecExample[]>(response);
    },

};

// Response configs API
export const responsesApi = {
    listByOperation: async (operationId: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses`);
        return handleResponse<ResponseConfig[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/responses/${id}`);
        return handleResponse<ResponseConfig>(response);
    },

    create: async (operationId: string, data: import('../types').ResponseConfigInput) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<ResponseConfig>(response);
    },

    update: async (id: string, data: Partial<import('../types').ResponseConfigInput>, rev?: number) =>
        writeRecord<ResponseConfig>(`${API_BASE}/responses/${id}`, { method: 'PUT', record: ['response', id], rev, body: data }),

    delete: async (id: string, rev?: number) =>
        writeRecord<{ message: string }>(`${API_BASE}/responses/${id}`, { method: 'DELETE', record: ['response', id], rev }),

    updatePriority: async (id: string, priority: number, rev?: number) =>
        writeRecord<ResponseConfig>(`${API_BASE}/responses/${id}/priority`, { method: 'PUT', record: ['response', id], rev, body: { priority } }),

    clone: async (id: string, name: string) => {
        const response = await fetch(`${API_BASE}/responses/${id}/clone`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name }),
        });
        return handleResponse<import('../types').ResponseConfig>(response);
    },
};

// Collection Responses API
export const collectionResponsesApi = {
    preview: async (operationId: string, data: import('../types').CollectionResponsePreviewRequest) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/collection-responses/preview`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').CollectionResponsePreviewResult>(response);
    },
};

// Templates API
export const templatesApi = {
    validate: async (body: string) => {
        const response = await fetch(`${API_BASE}/templates/validate`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ body }),
        });

        if (response.ok) {
            return { valid: true as const };
        }

        const error = await response.json().catch(() => ({ error: 'Invalid template' }));
        return { valid: false as const, error: error.error || 'Invalid template' };
    },
};

// Conditions API
export const conditionsApi = {
    listRegexPatterns: async () => {
        const response = await fetch(`${API_BASE}/conditions/regex-patterns`);
        return handleResponse<{ token: string; description: string; pattern: string }[]>(response);
    },
};

// Statistics API
export const statsApi = {
    getGlobal: async () => {
        const response = await fetch(`${API_BASE}/stats`);
        return handleResponse<import('../types').GlobalStats>(response);
    },

    createStream: () => {
        return new EventSource(`${API_BASE}/stats/stream`);
    },

    getBySpec: async (specId: string) => {
        const response = await fetch(`${API_BASE}/stats/specs/${specId}`);
        return handleResponse<import('../types').SpecStats>(response);
    },

    getByOperation: async (operationId: string) => {
        const response = await fetch(`${API_BASE}/stats/operations/${operationId}`);
        return handleResponse<import('../types').SpecStats>(response);
    },

    reset: async () => {
        const response = await fetch(`${API_BASE}/stats/reset`, {
            method: 'POST',
        });
        return handleResponse<{ message: string }>(response);
    },
};

// Traces API
export const tracesApi = {
    list: async (params?: { specId?: string; operationId?: string; method?: string }) => {
        const searchParams = new URLSearchParams();
        if (params?.specId) searchParams.set('specId', params.specId);
        if (params?.operationId) searchParams.set('operationId', params.operationId);
        if (params?.method) searchParams.set('method', params.method);

        const response = await fetch(`${API_BASE}/traces?${searchParams}`);
        return handleResponse<import('../types').Trace[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/traces/${id}`);
        return handleResponse<import('../types').Trace>(response);
    },

    clear: async (specId?: string) => {
        const url = specId ? `${API_BASE}/traces?specId=${specId}` : `${API_BASE}/traces`;
        const response = await fetch(url, {
            method: 'DELETE',
        });
        return handleResponse<{ message: string }>(response);
    },

    // WebSocket for live traces
    createStream: () => {
        const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        return new WebSocket(`${protocol}//${window.location.host}/_api/traces/stream`);
    },
};

// Health API
export const healthApi = {
    check: async () => {
        const response = await fetch(`${API_BASE}/health`);
        return handleResponse<{ status: string }>(response);
    },
};

// Branding API
export const brandingApi = {
    get: async () => {
        const response = await fetch(`${API_BASE}/branding`);
        return handleResponse<{ appTitle: string; appSubtitle: string }>(response);
    },
};

// Routes API
export const routesApi = {
    get: async () => {
        const response = await fetch(`${API_BASE}/routes`);
        return handleResponse<Record<string, string[]>>(response);
    },
};

// Scripts API
export const scriptsApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/scripts`);
        return handleResponse<import('../types').Script[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/scripts/${id}`);
        return handleResponse<import('../types').Script>(response);
    },

    create: async (data: import('../types').ScriptInput) => {
        const response = await fetch(`${API_BASE}/scripts`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').Script>(response);
    },

    update: async (id: string, data: import('../types').ScriptInput, rev?: number) =>
        writeRecord<import('../types').Script>(`${API_BASE}/scripts/${id}`, { method: 'PUT', record: ['script', id], rev, body: data }),

    delete: async (id: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/scripts/${id}`, { method: 'DELETE', record: ['script', id], rev }),

    validate: async (source: string) => {
        const response = await fetch(`${API_BASE}/scripts/validate`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ source }),
        });
        return handleResponse<{ valid: boolean; error: string | null }>(response);
    },

    /** specId, when given, lets the script use that spec's state machines (with instances that last only for the test). */
    testSource: async (source: string, timeout: number, input: {
        path?: Record<string, string>;
        query?: Record<string, string>;
        header?: Record<string, string>;
        body?: unknown;
    }, specId?: string) => {
        const response = await fetch(`${API_BASE}/scripts/test-source`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ source, timeout, input, ...(specId ? { specId } : {}) }),
        });
        return handleResponse<{ output: unknown; durationMs: number; logs?: string[]; error: string | null }>(response);
    },

    test: async (id: string, input: {
        path?: Record<string, string>;
        query?: Record<string, string>;
        header?: Record<string, string>;
        body?: unknown;
    }, specId?: string) => {
        const response = await fetch(`${API_BASE}/scripts/${id}/test`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ input, ...(specId ? { specId } : {}) }),
        });
        return handleResponse<{ output: unknown; durationMs: number; error: string | null }>(response);
    },
};

// Script Bindings API
export const scriptBindingsApi = {
    listByOperation: async (operationId: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/scripts`);
        return handleResponse<import('../types').ScriptBinding[]>(response);
    },

    create: async (operationId: string, data: import('../types').ScriptBindingInput) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/scripts`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').ScriptBinding>(response);
    },

    update: async (operationId: string, bindingId: string, data: Partial<import('../types').ScriptBindingInput>, rev?: number) =>
        writeRecord<import('../types').ScriptBinding>(`${API_BASE}/operations/${operationId}/scripts/${bindingId}`, { method: 'PUT', record: ['binding', bindingId], rev, body: data }),

    delete: async (operationId: string, bindingId: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/operations/${operationId}/scripts/${bindingId}`, { method: 'DELETE', record: ['binding', bindingId], rev }),

    reorder: async (operationId: string, items: { id: string; order: number }[]) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/scripts/reorder`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(items),
        });
        return handleResponse<import('../types').ScriptBinding[]>(response);
    },
};

export const specScriptBindingsApi = {
    list: async (specId: string) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/scripts`);
        return handleResponse<import('../types').ScriptBinding[]>(response);
    },

    create: async (specId: string, data: import('../types').ScriptBindingInput) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/scripts`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').ScriptBinding>(response);
    },

    update: async (specId: string, bindingId: string, data: Partial<import('../types').ScriptBindingInput>, rev?: number) =>
        writeRecord<import('../types').ScriptBinding>(`${API_BASE}/specs/${specId}/scripts/${bindingId}`, { method: 'PUT', record: ['binding', bindingId], rev, body: data }),

    delete: async (specId: string, bindingId: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/specs/${specId}/scripts/${bindingId}`, { method: 'DELETE', record: ['binding', bindingId], rev }),

    reorder: async (specId: string, items: { id: string; order: number }[]) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/scripts/reorder`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(items),
        });
        return handleResponse<import('../types').ScriptBinding[]>(response);
    },
};

export const responseScriptBindingsApi = {
    listByResponse: async (operationId: string, responseConfigId: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/scripts`);
        return handleResponse<import('../types').ScriptBinding[]>(response);
    },

    create: async (operationId: string, responseConfigId: string, data: import('../types').ScriptBindingInput) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/scripts`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').ScriptBinding>(response);
    },

    update: async (operationId: string, responseConfigId: string, bindingId: string, data: Partial<import('../types').ScriptBindingInput>, rev?: number) =>
        writeRecord<import('../types').ScriptBinding>(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/scripts/${bindingId}`, { method: 'PUT', record: ['binding', bindingId], rev, body: data }),

    delete: async (operationId: string, responseConfigId: string, bindingId: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/scripts/${bindingId}`, { method: 'DELETE', record: ['binding', bindingId], rev }),

    reorder: async (operationId: string, responseConfigId: string, items: { id: string; order: number }[]) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/scripts/reorder`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(items),
        });
        return handleResponse<import('../types').ScriptBinding[]>(response);
    },
};

// Collection Mappings API
export const collectionMappingsApi = {
    listBySpec: async (specId: string) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/mappings`);
        return handleResponse<import('../types').CollectionMapping[]>(response);
    },

    createForSpec: async (specId: string, data: import('../types').CollectionMappingInput) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/mappings`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').CollectionMapping>(response);
    },

    listByOperation: async (operationId: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/mappings`);
        return handleResponse<import('../types').CollectionMapping[]>(response);
    },

    createForOperation: async (operationId: string, data: import('../types').CollectionMappingInput) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/mappings`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').CollectionMapping>(response);
    },

    listByResponse: async (operationId: string, responseConfigId: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/mappings`);
        return handleResponse<import('../types').CollectionMapping[]>(response);
    },

    create: async (operationId: string, responseConfigId: string, data: import('../types').CollectionMappingInput) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/responses/${responseConfigId}/mappings`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').CollectionMapping>(response);
    },

    update: async (mappingId: string, data: import('../types').CollectionMappingInput, rev?: number) =>
        writeRecord<import('../types').CollectionMapping>(`${API_BASE}/mappings/${mappingId}`, { method: 'PUT', record: ['mapping', mappingId], rev, body: data }),

    delete: async (mappingId: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/mappings/${mappingId}`, { method: 'DELETE', record: ['mapping', mappingId], rev }),
};

// Validation Rules API
export const validationRulesApi = {
    listBySpec: async (specId: string) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/validations`);
        return handleResponse<import('../types').ValidationRule[]>(response);
    },

    listByOperation: async (operationId: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/validations`);
        return handleResponse<import('../types').ValidationRule[]>(response);
    },

    createForSpec: async (specId: string, data: import('../types').ValidationInput) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/validations`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').ValidationRule>(response);
    },

    createForOperation: async (operationId: string, data: import('../types').ValidationInput) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/validations`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data),
        });
        return handleResponse<import('../types').ValidationRule>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/validations/${id}`);
        return handleResponse<import('../types').ValidationRule>(response);
    },

    update: async (id: string, data: import('../types').ValidationInput, rev?: number) =>
        writeRecord<import('../types').ValidationRule>(`${API_BASE}/validations/${id}`, { method: 'PUT', record: ['validation', id], rev, body: data }),

    delete: async (id: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/validations/${id}`, { method: 'DELETE', record: ['validation', id], rev }),
};

// Global Store API
export const storeApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/store`);
        return handleResponse<import('../types').StoreEntry[]>(response);
    },

    get: async (key: string) => {
        const response = await fetch(`${API_BASE}/store/${encodeURIComponent(key)}`);
        return handleResponse<{ key: string; value: unknown }>(response);
    },

    upsert: async (key: string, value: unknown) => {
        const response = await fetch(`${API_BASE}/store/${encodeURIComponent(key)}`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ value }),
        });
        return handleResponse<{ key: string; value: unknown }>(response);
    },

    delete: async (key: string) => {
        const response = await fetch(`${API_BASE}/store/${encodeURIComponent(key)}`, {
            method: 'DELETE',
        });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },

    clear: async () => {
        const response = await fetch(`${API_BASE}/store?confirm=true`, {
            method: 'DELETE',
        });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },
};

// Collections API
export const collectionsApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/store/collections`);
        return handleResponse<import('../types').CollectionInfo[]>(response);
    },

    get: async (name: string) => {
        const response = await fetch(`${API_BASE}/store/collections/${encodeURIComponent(name)}`);
        return handleResponse<import('../types').CollectionDocument[]>(response);
    },

    insert: async (name: string, doc: import('../types').CollectionDocument) => {
        const response = await fetch(`${API_BASE}/store/collections/${encodeURIComponent(name)}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(doc),
        });
        return handleResponse<import('../types').CollectionDocument>(response);
    },

    update: async (name: string, index: number, changes: import('../types').CollectionDocument) => {
        const response = await fetch(`${API_BASE}/store/collections/${encodeURIComponent(name)}/${index}`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(changes),
        });
        return handleResponse<import('../types').CollectionDocument>(response);
    },

    deleteDoc: async (name: string, index: number) => {
        const response = await fetch(`${API_BASE}/store/collections/${encodeURIComponent(name)}/${index}`, {
            method: 'DELETE',
        });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },

    clear: async (name: string) => {
        const response = await fetch(`${API_BASE}/store/collections/${encodeURIComponent(name)}`, {
            method: 'DELETE',
        });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },
};

// Sessions API
export const sessionsApi = {
    list: async () => {
        const response = await fetch(`${API_BASE}/sessions`);
        return handleResponse<import('../types').SessionListResponse>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/sessions/${encodeURIComponent(id)}`);
        return handleResponse<import('../types').SessionInfo>(response);
    },

    invalidate: async (id: string) => {
        const response = await fetch(`${API_BASE}/sessions/${encodeURIComponent(id)}`, {
            method: 'DELETE',
        });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },

    invalidateAll: async () => {
        const response = await fetch(`${API_BASE}/sessions?confirm=true`, {
            method: 'DELETE',
        });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },
};
// Archives API
export const archivesApi = {
    info: async () => {
        const response = await fetch(`${API_BASE}/archives/info`);
        return handleResponse<{ mode: 'full' | 'snapshot' }>(response);
    },

    list: async () => {
        const response = await fetch(`${API_BASE}/archives`);
        return handleResponse<import('../types').ArchiveMeta[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/archives/${id}`);
        return handleResponse<import('../types').ArchiveMeta>(response);
    },

    create: async (label?: string) => {
        const response = await fetch(`${API_BASE}/archives`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ label: label ?? '' }),
        });
        return handleResponse<import('../types').ArchiveMeta>(response);
    },

    delete: async (id: string) => {
        const response = await fetch(`${API_BASE}/archives/${id}`, { method: 'DELETE' });
        if (!response.ok && response.status !== 204) {
            const text = await response.text();
            throw new Error(text || `HTTP ${response.status}`);
        }
    },

    downloadUrl: (id: string) => `${API_BASE}/archives/${id}/download`,

    snapshotDownloadUrl: () => `${API_BASE}/archives/snapshot`,

    upload: async (file: File, label?: string) => {
        const form = new FormData();
        form.append('archive', file);
        if (label) form.append('label', label);
        const response = await fetch(`${API_BASE}/archives/upload`, {
            method: 'POST',
            body: form,
        });
        return handleResponse<import('../types').ArchiveMeta>(response);
    },

    restoreSnapshot: async (file: File) => {
        const form = new FormData();
        form.append('archive', file);
        const response = await fetch(`${API_BASE}/archives/snapshot/restore`, {
            method: 'POST',
            body: form,
        });
        return handleResponse<import('../types').RestoreResponse>(response);
    },

    restore: async (id: string, opts: {
        createBackupFirst: boolean;
        backupLabel?: string;
        wipeFirst: boolean;
    }) => {
        const response = await fetch(`${API_BASE}/archives/${id}/restore`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                createBackupFirst: opts.createBackupFirst,
                backupLabel: opts.backupLabel ?? '',
                wipeFirst: opts.wipeFirst,
            }),
        });
        return handleResponse<import('../types').RestoreResponse>(response);
    },
};

// AI generation API
export const aiApi = {
    generateResponse: async (operationId: string, userPrompt?: string) => {
        const response = await fetch(`${API_BASE}/operations/${operationId}/ai-response`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ userPrompt: userPrompt ?? '' }),
        });
        return handleResponse<import('../types').ResponseConfig>(response);
    },

    generateScript: async (
        userPrompt: string,
        options?: { operationId?: string; currentSource?: string; history?: Array<{ role: 'user' | 'assistant'; content: string }> }
    ): Promise<{ source: string }> => {
        const response = await fetch(`${API_BASE}/scripts/ai-generate`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                userPrompt,
                operationId: options?.operationId ?? '',
                currentSource: options?.currentSource ?? '',
                history: options?.history ?? [],
            }),
        });
        return handleResponse<{ source: string }>(response);
    },

    getStatus: async (): Promise<import('../types').AIStatus> => {
        const response = await fetch(`${API_BASE}/ai/status`);
        if (!response.ok) {
            return { configured: false, provider: 'openai' };
        }
        return handleResponse<import('../types').AIStatus>(response);
    },

    isConfigured: async (): Promise<boolean> => {
        const data = await aiApi.getStatus();
        return data.configured === true;
    },
};

// Pipeline API
export const pipelineApi = {
    list: async (scope: import('../types').PipelineScope, scopeId: string): Promise<{ steps: import('../types').PipelineStep[] }> => {
        const prefix = scope === 'spec' ? 'specs' : scope === 'operation' ? 'operations' : 'responses';
        const response = await fetch(`${API_BASE}/${prefix}/${scopeId}/pipeline`);
        return handleResponse<{ steps: import('../types').PipelineStep[] }>(response);
    },

    reorder: async (scope: import('../types').PipelineScope, scopeId: string, items: import('../types').PipelineReorderItem[]): Promise<{ reordered: number }> => {
        const prefix = scope === 'spec' ? 'specs' : scope === 'operation' ? 'operations' : 'responses';
        const response = await fetch(`${API_BASE}/${prefix}/${scopeId}/pipeline/reorder`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(items),
        });
        return handleResponse<{ reordered: number }>(response);
    },
};

// ── State machines ───────────────────────────────────────────────────────────

type SM = import('../types').StateMachine;
type SMBinding = import('../types').StateMachineBinding;

function jsonPost(body: unknown, signal?: AbortSignal): RequestInit {
    return { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal };
}

/**
 * The query that selects an instance scope, named as the server names it:
 * 'seed' for a session machine's seeds, 'session:<id>' for a session. Any
 * other scope ('global', or none for every scope) needs no query.
 */
function scopeQuery(scope?: string): string {
    if (scope === 'seed') return 'seed=true';
    if (scope?.startsWith('session:')) return `session=${encodeURIComponent(scope.slice('session:'.length))}`;
    return '';
}

/** Where a machine's instances live, with the query that selects the scope. */
function instanceRoot(machineId: string, scope?: string) {
    const q = scopeQuery(scope);
    return {
        base: `${API_BASE}/state-machines/${encodeURIComponent(machineId)}`,
        query: q ? `?${q}` : '',
    };
}

export const stateMachinesApi = {
    listBySpec: async (specId: string) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/state-machines`);
        return handleResponse<SM[]>(response);
    },

    get: async (id: string) => {
        const response = await fetch(`${API_BASE}/state-machines/${id}`);
        return handleResponse<SM>(response);
    },

    create: async (specId: string, machine: Partial<SM>) => {
        const response = await fetch(`${API_BASE}/specs/${specId}/state-machines`, jsonPost(machine));
        return handleResponse<SM>(response);
    },

    update: async (id: string, machine: Partial<SM>, rev?: number) =>
        writeRecord<SM>(`${API_BASE}/state-machines/${id}`, { method: 'PUT', record: ['state_machine', id], rev, body: machine }),

    delete: async (id: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/state-machines/${id}`, { method: 'DELETE', record: ['state_machine', id], rev }),

    /** Lints a draft; nothing is stored. */
    lint: async (machine: SM, signal?: AbortSignal) => {
        const response = await fetch(`${API_BASE}/state-machines/lint`, jsonPost(machine, signal));
        return handleResponse<import('../types').LintResult>(response);
    },

    /** Runs events against a draft or a stored machine; nothing is stored. */
    simulate: async (req: import('../types').SimulateRequest, signal?: AbortSignal) => {
        const response = await fetch(`${API_BASE}/state-machines/simulate`, jsonPost(req, signal));
        return handleResponse<import('../types').SimulateResponse>(response);
    },

    bindings: async (machineId: string) => {
        const response = await fetch(`${API_BASE}/state-machines/${machineId}/bindings`);
        return handleResponse<SMBinding[]>(response);
    },

    summary: async (machineId: string, scope?: string) => {
        const { base, query } = instanceRoot(machineId, scope);
        const response = await fetch(`${base}/summary${query}`);
        return handleResponse<import('../types').StateSummary>(response);
    },

    instances: async (machineId: string, opts: { scope?: string; state?: string; prefix?: string; cursor?: string; limit?: number } = {}) => {
        const params = new URLSearchParams(scopeQuery(opts.scope));
        if (opts.state) params.set('state', opts.state);
        if (opts.prefix) params.set('prefix', opts.prefix);
        if (opts.cursor) params.set('cursor', opts.cursor);
        if (opts.limit) params.set('limit', String(opts.limit));
        const qs = params.toString();
        const response = await fetch(`${API_BASE}/state-machines/${encodeURIComponent(machineId)}/instances${qs ? `?${qs}` : ''}`);
        return handleResponse<import('../types').StateInstancePage>(response);
    },

    instance: async (machineId: string, key: string, scope?: string) => {
        const { base, query } = instanceRoot(machineId, scope);
        const response = await fetch(`${base}/instances/${encodeURIComponent(key)}${query}`);
        return handleResponse<import('../types').StateInstance>(response);
    },

    /**
     * Sends an event. A rejection (422) still returns its result, so the
     * caller can show why; other errors throw.
     */
    sendEvent: async (machineId: string, key: string, event: import('../types').StateEventInput, scope?: string) => {
        const { base, query } = instanceRoot(machineId, scope);
        const response = await fetch(`${base}/instances/${encodeURIComponent(key)}/events${query}`, jsonPost(event));
        if (response.status === 422 || response.status === 409) {
            const body = await response.clone().json().catch(() => null);
            if (body && typeof body === 'object' && '_status' in body) {
                return body as import('../types').StateResult;
            }
        }
        return handleResponse<import('../types').StateResult>(response);
    },

    /** Sets an instance's state and attributes. version 0 overwrites whatever is there. */
    setInstance: async (machineId: string, key: string, body: { state: string; attributes?: Record<string, unknown> }, version: number, scope?: string) => {
        const { base, query } = instanceRoot(machineId, scope);
        const headers: Record<string, string> = { 'Content-Type': 'application/json' };
        if (version > 0) headers['If-Match'] = `"${version}"`;
        const response = await fetch(`${base}/instances/${encodeURIComponent(key)}${query}`, {
            method: 'PUT', headers, body: JSON.stringify(body),
        });
        return handleResponse<import('../types').StateInstance>(response);
    },

    deleteInstance: async (machineId: string, key: string, scope?: string) => {
        const { base, query } = instanceRoot(machineId, scope);
        const response = await fetch(`${base}/instances/${encodeURIComponent(key)}${query}`, { method: 'DELETE' });
        return handleResponse<void>(response);
    },

    /** Deletes every instance in one scope (the global one, one session, or the seeds). */
    deleteInstances: async (machineId: string, scope?: string) => {
        const { base, query } = instanceRoot(machineId, scope);
        const response = await fetch(`${base}/instances${query}`, { method: 'DELETE' });
        return handleResponse<{ deleted: number }>(response);
    },
};

export type StateBindingTarget =
    | { scope: 'spec'; specId: string }
    | { scope: 'operation'; operationId: string }
    | { scope: 'response'; operationId: string; responseId: string };

function bindingsUrl(t: StateBindingTarget) {
    switch (t.scope) {
        case 'spec': return `${API_BASE}/specs/${t.specId}/state-machine-bindings`;
        case 'operation': return `${API_BASE}/operations/${t.operationId}/state-machine-bindings`;
        case 'response': return `${API_BASE}/operations/${t.operationId}/responses/${t.responseId}/state-machine-bindings`;
    }
}

export const stateBindingsApi = {
    list: async (t: StateBindingTarget) => {
        const response = await fetch(bindingsUrl(t));
        return handleResponse<SMBinding[]>(response);
    },

    create: async (t: StateBindingTarget, input: import('../types').StateBindingInput) => {
        const response = await fetch(bindingsUrl(t), jsonPost(input));
        return handleResponse<SMBinding>(response);
    },

    update: async (id: string, input: import('../types').StateBindingInput, rev?: number) =>
        writeRecord<SMBinding>(`${API_BASE}/state-machine-bindings/${id}`, { method: 'PUT', record: ['state_machine_binding', id], rev, body: input }),

    delete: async (id: string, rev?: number) =>
        writeRecord<void>(`${API_BASE}/state-machine-bindings/${id}`, { method: 'DELETE', record: ['state_machine_binding', id], rev }),
};
