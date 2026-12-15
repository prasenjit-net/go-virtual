/**
 * How a request is processed, as one line of stages, with the pipeline being
 * edited highlighted: where its steps run, and what they can and cannot see.
 */
import { Fragment } from 'react'
import { ChevronRight } from 'lucide-react'
import clsx from 'clsx'
import type { PipelineScope } from '../../types'

interface Stage {
    label: string
    /** What happens there, in a few words. */
    title: string
    /** The pipeline scope this stage is, if it is one. */
    scope?: PipelineScope
}

export const STAGES: Stage[] = [
    { label: 'Route & session', title: 'The spec and operation are matched by method and path, and the session is read from its header.' },
    { label: 'Recorded response', title: 'A response recorded from the proxy for the same request signature is served at once, and nothing below runs.' },
    { label: 'Spec pipeline', scope: 'spec', title: 'The spec\'s steps, in order, on every request to the spec.' },
    { label: 'Proxy', title: 'When the proxy is on and its conditions hold, the request is forwarded, and nothing below runs.' },
    { label: 'Operation pipeline', scope: 'operation', title: 'The operation\'s steps, in order. They see the spec pipeline\'s results.' },
    { label: 'Response matching', title: 'The first response whose conditions hold, by priority. Conditions can use every result so far.' },
    { label: 'Response pipeline', scope: 'response', title: 'The chosen response\'s steps, in order, for this outcome only.' },
    { label: 'Render', title: 'The response body and headers are rendered from their templates, with .Script, .Validation, .Collection and .State.' },
]

export default function PipelineFlow({ scope, className }: { scope: PipelineScope; className?: string }) {
    return (
        <ol aria-label="Request processing" className={clsx('flex flex-wrap items-center gap-1 text-[11px]', className)}>
            {STAGES.map((st, i) => {
                const here = st.scope === scope
                return (
                    <Fragment key={st.label}>
                        {i > 0 && <ChevronRight aria-hidden className="w-3 h-3 text-gray-300 dark:text-slate-600 flex-shrink-0" />}
                        <li title={st.title} aria-current={here ? 'step' : undefined}
                            className={clsx('px-1.5 py-0.5 rounded border whitespace-nowrap',
                                here
                                    ? 'border-primary-500 bg-primary-50 text-primary-700 font-semibold dark:bg-primary-950/40 dark:text-primary-300'
                                    : st.scope
                                        ? 'border-gray-300 text-gray-600 dark:border-slate-600 dark:text-slate-300'
                                        : 'border-transparent text-gray-400 dark:text-slate-500')}>
                            {st.label}{here ? ' (this one)' : ''}
                        </li>
                    </Fragment>
                )
            })}
        </ol>
    )
}
