/**
 * Export and import of a machine's definition as a JSON file. A file holds
 * the definition only: no ID, spec or revision, so it can be imported into
 * any spec. Import also accepts a machine as the admin API returns it.
 */
import type { MachineAttribute, MachineState, MachineTransition, StateMachine } from '../../../types'

export const EXPORT_FORMAT = 'go-virtual/state-machine'
export const EXPORT_VERSION = 1

/** The definition fields a file carries. */
export type MachineDefinition = Pick<StateMachine,
    'name' | 'description' | 'enabled' | 'visibility' | 'onMissingInstance' | 'initialState' | 'states' | 'attributes' | 'transitions'>

export function definitionOf(m: StateMachine): MachineDefinition {
    return {
        name: m.name,
        ...(m.description ? { description: m.description } : {}),
        enabled: m.enabled,
        visibility: m.visibility,
        onMissingInstance: m.onMissingInstance,
        initialState: m.initialState,
        states: m.states,
        attributes: m.attributes,
        transitions: m.transitions,
    }
}

export function exportMachine(m: StateMachine): string {
    return JSON.stringify({ format: EXPORT_FORMAT, version: EXPORT_VERSION, machine: definitionOf(m) }, null, 2) + '\n'
}

/** A file name for an export: the machine's name, made safe. */
export function exportFileName(m: StateMachine): string {
    const base = m.name.replace(/[^A-Za-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '') || 'state-machine'
    return `${base}.state-machine.json`
}

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const isStr = (v: unknown): v is string => typeof v === 'string'

/**
 * Reads a file. The checks here are only of shape, so that the designer can
 * draw what it reads; the lint checks the rest, as for any draft.
 */
export function parseMachine(text: string): { definition: MachineDefinition } | { error: string } {
    let raw: unknown
    try {
        raw = JSON.parse(text)
    } catch (e) {
        return { error: `The file is not JSON: ${(e as Error).message}` }
    }
    if (!isObj(raw)) return { error: 'The file does not hold a state machine.' }
    let m: unknown = raw
    if ('format' in raw) {
        if (raw.format !== EXPORT_FORMAT) return { error: `Unknown format "${String(raw.format)}".` }
        if (typeof raw.version !== 'number' || raw.version > EXPORT_VERSION) {
            return { error: `The file is version ${String(raw.version)}; this version of go-virtual reads version ${EXPORT_VERSION}.` }
        }
        m = raw.machine
    }
    if (!isObj(m)) return { error: 'The file does not hold a state machine.' }
    if (!Array.isArray(m.states) || !m.states.every((s) => isObj(s) && isStr(s.name))) {
        return { error: 'states must be a list of states, each with a name.' }
    }
    const transitions = m.transitions ?? []
    if (!Array.isArray(transitions) || !transitions.every((t) =>
        isObj(t) && isStr(t.id) && (isStr(t.event) || isStr(t.after)) && isStr(t.to) && Array.isArray(t.from) && t.from.every(isStr))) {
        return { error: 'transitions must be a list, each with an id, an event (or a delay, after), a from list and a to.' }
    }
    const attributes = m.attributes ?? []
    if (!Array.isArray(attributes) || !attributes.every((a) => isObj(a) && isStr(a.name) && isStr(a.type))) {
        return { error: 'attributes must be a list, each with a name and a type.' }
    }
    const states = m.states as MachineState[]
    return {
        definition: {
            name: isStr(m.name) ? m.name : '',
            ...(isStr(m.description) && m.description ? { description: m.description } : {}),
            enabled: typeof m.enabled === 'boolean' ? m.enabled : true,
            visibility: m.visibility === 'global' ? 'global' : 'session',
            onMissingInstance: m.onMissingInstance === 'reject' ? 'reject' : 'create',
            initialState: isStr(m.initialState) ? m.initialState : states[0]?.name ?? '',
            states,
            attributes: attributes as MachineAttribute[],
            transitions: (transitions as MachineTransition[]).map((t) => (isStr(t.event) ? t : { ...t, event: '' })),
        },
    }
}

/**
 * The draft after importing a definition into machine `into`: everything but
 * its identity (ID, spec, revision) and its name, which stays unique in the spec.
 */
export function importInto(into: StateMachine, def: MachineDefinition): StateMachine {
    return { ...into, ...def, name: into.name, description: def.description }
}
