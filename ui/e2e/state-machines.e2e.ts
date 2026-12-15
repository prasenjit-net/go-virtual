/**
 * Smoke tests for the state machine designer: build a machine on the canvas,
 * check the lint, save, simulate, and round-trip it through a file.
 */
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { readFile, writeFile } from 'node:fs/promises'

const SPEC = `openapi: 3.0.0
info: {title: Orders, version: "1.0"}
paths:
  /orders/{id}:
    get:
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
`

async function createSpec(request: APIRequestContext, name: string): Promise<string> {
    const r = await request.post('/_api/specs', { data: { name, content: SPEC, basePath: `/${name}` } })
    expect(r.ok(), await r.text()).toBeTruthy()
    return (await r.json()).id
}

test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => {
        localStorage.setItem('pwa-install-dismissed', '1')
        localStorage.setItem('sm.view', 'diagram')
    })
})

const node = (page: Page, state: string) => page.locator(`.react-flow__node[data-id="s:${state}"]`)
const simulator = (page: Page) => page.getByRole('region', { name: 'Simulator' })

async function centre(l: Locator) {
    const b = await l.boundingBox()
    if (!b) throw new Error('not visible')
    return { x: b.x + b.width / 2, y: b.y + b.height / 2 }
}

/** Drags with the mouse in small steps, as React Flow needs to see the move. */
async function drag(page: Page, from: { x: number; y: number }, to: { x: number; y: number }) {
    await page.mouse.move(from.x, from.y)
    await page.mouse.down()
    await page.mouse.move(to.x, to.y, { steps: 15 })
    await page.mouse.up()
}

test('build a machine on the canvas, save it and simulate it', async ({ page, request }) => {
    const specId = await createSpec(request, 'e2e-build')
    await page.goto(`/_ui/specs/${specId}`)

    await page.getByRole('button', { name: 'New Machine' }).click()
    await page.getByPlaceholder('order').fill('order')
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(page).toHaveURL(/\/state-machines\//)
    await expect(node(page, 'created')).toBeVisible()

    // Make room: a single state is fitted at the largest zoom.
    for (let i = 0; i < 4; i++) await page.locator('.react-flow__controls-zoomout').click()
    const pane = await centre(page.locator('.react-flow__pane'))

    // Two states, by double-clicking the canvas.
    await page.mouse.dblclick(pane.x + 260, pane.y)
    await page.mouse.dblclick(pane.x + 260, pane.y + 160)
    await expect(node(page, 'state1')).toBeVisible()
    await expect(node(page, 'state2')).toBeVisible()
    await expect(page.getByText('unsaved changes')).toBeVisible()

    // A transition: drag from created's right handle onto state1.
    await drag(page, await centre(node(page, 'created').locator('.react-flow__handle-right')), await centre(node(page, 'state1')))
    const eventInput = page.getByLabel('Event', { exact: true })
    await expect(eventInput).toBeFocused()
    await eventInput.fill('pay')
    await eventInput.blur()
    await expect(page.locator('[data-edge-id]').filter({ hasText: 'pay' })).toBeVisible()

    // A guard on it: the event's amount must be over 0.
    await page.getByRole('button', { name: 'Add condition' }).click()
    await page.getByPlaceholder('event attribute').fill('amount')
    const row = page.getByPlaceholder('event attribute').locator('xpath=..')
    await row.locator('select').nth(1).selectOption('gt')
    await row.getByPlaceholder('value').fill('0')
    await expect(page.locator('[data-edge-id]').filter({ hasText: 'pay [' })).toBeVisible()

    // The lint sees that state2 cannot be reached, as a warning: saving is allowed.
    await expect(page.getByText(/state "state2" cannot be reached/)).toBeVisible()
    await expect(node(page, 'state2').locator('.ring-amber-400')).toBeVisible()

    const save = page.getByRole('button', { name: 'Save' })
    await expect(save).toBeEnabled()
    await save.click()
    await expect(page.getByText('unsaved changes')).toBeHidden()

    // Saved: a reload draws the same machine.
    await page.reload()
    await expect(node(page, 'state1')).toBeVisible()
    await expect(page.locator('[data-edge-id]').filter({ hasText: 'pay [' })).toBeVisible()

    // Simulate: the guard rejects pay without an amount, then takes it with one.
    const sim = simulator(page)
    await sim.getByRole('button', { name: /Simulate/ }).click()
    await sim.getByRole('button', { name: 'pay', exact: true }).click()
    await expect(sim.locator('ol li').nth(1)).toContainText('rejected')
    await expect(sim.getByText('guard did not hold')).toBeVisible()

    await sim.getByRole('button', { name: 'Step back' }).click()
    await sim.getByPlaceholder('{"amount": 10}').fill('{"amount": 5}')
    await sim.getByRole('button', { name: 'pay', exact: true }).click()
    await expect(sim.locator('ol li').nth(1)).toContainText('applied')
    await expect(sim.locator('ol li').nth(1)).toContainText('created → state1')
    await expect(node(page, 'state1').locator('.border-emerald-500')).toBeVisible()
    await expect(page.locator('.react-flow__edge.animated')).toHaveCount(2)
})

test('export a machine and import it into another', async ({ page, request }, info) => {
    const specId = await createSpec(request, 'e2e-io')
    const mk = async (name: string, states: string[]) => {
        const r = await request.post(`/_api/specs/${specId}/state-machines`, {
            data: {
                name, enabled: true, visibility: 'global', onMissingInstance: 'create', initialState: states[0],
                states: states.map((s, i) => ({ name: s, layout: { x: i * 240, y: 0 } })),
                attributes: [],
                transitions: states.slice(1).map((s, i) => ({ id: `t${i + 1}`, event: `go${i + 1}`, from: [states[i]], to: s })),
            },
        })
        expect(r.ok(), await r.text()).toBeTruthy()
        return (await r.json()).id as string
    }
    const source = await mk('source', ['a', 'b', 'c'])
    const target = await mk('target', ['x'])

    await page.goto(`/_ui/specs/${specId}/state-machines/${source}`)
    await expect(node(page, 'c')).toBeVisible()
    const [download] = await Promise.all([
        page.waitForEvent('download'),
        page.getByRole('button', { name: 'Export' }).click(),
    ])
    expect(download.suggestedFilename()).toBe('source.state-machine.json')
    const file = info.outputPath('source.json')
    await download.saveAs(file)
    const exported = JSON.parse(await readFile(file, 'utf8'))
    expect(exported.format).toBe('go-virtual/state-machine')
    expect(exported.machine.id).toBeUndefined()
    expect(exported.machine.states.map((s: { name: string }) => s.name)).toEqual(['a', 'b', 'c'])

    // Into the other machine: its definition is replaced, its name kept.
    await page.goto(`/_ui/specs/${specId}/state-machines/${target}`)
    await expect(node(page, 'x')).toBeVisible()
    await page.getByLabel('Import a definition').setInputFiles(file)
    await expect(page.getByText(/Imported source\.json/)).toBeVisible()
    await expect(node(page, 'c')).toBeVisible()
    await expect(node(page, 'x')).toHaveCount(0)
    await expect(page.locator('h1')).toHaveText('target')

    // Undo brings the old definition back; redo and save keep the import.
    await page.getByTitle('Undo (⌘Z)').click()
    await expect(node(page, 'x')).toBeVisible()
    await page.getByTitle('Redo (⇧⌘Z)').click()
    await expect(node(page, 'c')).toBeVisible()
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('unsaved changes')).toBeHidden()
    const saved = await (await request.get(`/_api/state-machines/${target}`)).json()
    expect(saved.name).toBe('target')
    expect(saved.states.map((s: { name: string }) => s.name)).toEqual(['a', 'b', 'c'])

    // A file that is not a machine is refused, and the draft is left alone.
    const bad = info.outputPath('bad.json')
    await writeFile(bad, '{"states": "no"}')
    await page.getByLabel('Import a definition').setInputFiles(bad)
    await expect(page.getByText(/states must be a list/)).toBeVisible()
    await expect(page.getByText('unsaved changes')).toBeHidden()
})

test('make a transition timed and simulate a wait', async ({ page, request }) => {
    const specId = await createSpec(request, 'e2e-timed')
    const r = await request.post(`/_api/specs/${specId}/state-machines`, {
        data: {
            name: 'job', enabled: true, visibility: 'global', onMissingInstance: 'create', initialState: 'queued',
            states: [
                { name: 'queued', layout: { x: 0, y: 0 } },
                { name: 'running', layout: { x: 260, y: 0 } },
                { name: 'done', final: true, layout: { x: 520, y: 0 } },
            ],
            attributes: [],
            transitions: [
                { id: 'go', event: 'go', from: ['queued'], to: 'running' },
                { id: 'finish', event: 'finish', from: ['running'], to: 'done' },
            ],
        },
    })
    expect(r.ok(), await r.text()).toBeTruthy()
    const machine = await r.json()
    await page.goto(`/_ui/specs/${specId}/state-machines/${machine.id}`)

    // Select the finish arrow and make it timed.
    await page.locator('[data-edge-id="finish@running"]').click()
    await page.getByLabel('Taken by').selectOption('after')
    await page.getByLabel('Delay').fill('45s')
    await page.getByLabel('Delay').blur()
    await expect(page.locator('[data-edge-id="finish@running"]')).toHaveText('after 45s')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('unsaved changes')).toBeHidden()
    const saved = await (await request.get(`/_api/state-machines/${machine.id}`)).json()
    expect(saved.transitions[1]).toMatchObject({ id: 'finish', event: '', after: '45s' })

    // Simulate: go, then wait for the timer.
    const sim = simulator(page)
    await sim.getByRole('button', { name: /Simulate/ }).click()
    await sim.getByRole('button', { name: 'go', exact: true }).click()
    await expect(sim.locator('ol li').nth(1)).toContainText('queued → running')
    await sim.getByRole('button', { name: 'wait 45s' }).click()
    await expect(sim.locator('ol li').nth(2)).toContainText('wait 45s')
    await expect(sim.locator('ol li').nth(2)).toContainText('running → done')
    await expect(node(page, 'done').locator('.border-emerald-500')).toBeVisible()
    await expect(page.locator('.react-flow__edge.animated[data-id="finish@running"]')).toHaveCount(1)
})

test('seed an instance that every session sees', async ({ page, request }) => {
    const specId = await createSpec(request, 'e2e-seed')
    const r = await request.post(`/_api/specs/${specId}/state-machines`, {
        data: {
            name: 'order', enabled: true, visibility: 'session', onMissingInstance: 'create', initialState: 'created',
            states: [{ name: 'created' }, { name: 'paid' }, { name: 'shipped', final: true }],
            attributes: [],
            transitions: [
                { id: 'pay', event: 'pay', from: ['created'], to: 'paid' },
                { id: 'ship', event: 'ship', from: ['paid'], to: 'shipped' },
            ],
        },
    })
    expect(r.ok(), await r.text()).toBeTruthy()
    const machine = await r.json()
    await page.goto(`/_ui/specs/${specId}/state-machines/${machine.id}`)
    await page.getByRole('button', { name: /^instances/ }).click()

    // Seed o-1 as paid.
    await page.getByLabel('Seeds').check()
    await expect(page.getByLabel('Session')).toBeDisabled()
    await page.getByLabel('Instance key').fill('o-1')
    await page.getByRole('button', { name: 'Open', exact: true }).click()
    await expect(page.getByText('No seed with this key yet.')).toBeVisible()
    await page.getByLabel('State to set').selectOption('paid')
    await page.getByRole('button', { name: 'Set', exact: true }).click()
    const rows = page.locator('table tbody tr')
    await expect(rows).toHaveCount(1)
    await expect(rows.first()).toContainText('seed')
    await expect(rows.first()).toContainText('paid')

    // A session sees the seed, and its first event copies it.
    const seen = await request.post(`/_api/state-machines/${machine.id}/instances/o-1/events?session=s1`, { data: { event: 'ship' } })
    expect(seen.ok(), await seen.text()).toBeTruthy()
    expect((await seen.json()).state).toBe('shipped')

    // Every scope: the seed, still paid, and the session's copy.
    await page.getByLabel('Seeds').uncheck()
    await page.getByRole('button', { name: 'Refresh' }).click()
    await expect(rows).toHaveCount(2)
    await expect(rows.filter({ hasText: 's1' })).toContainText('shipped')
    await expect(rows.filter({ hasText: 'seed' })).toContainText('paid')
})

test('a state machine binding is a step of the processing pipeline', async ({ page, request }) => {
    const specId = await createSpec(request, 'e2e-pipeline')
    const ops = await (await request.get(`/_api/specs/${specId}/operations`)).json()
    const opId = ops[0].id
    const m = await request.post(`/_api/specs/${specId}/state-machines`, {
        data: {
            name: 'order', enabled: true, visibility: 'global', onMissingInstance: 'create', initialState: 'created',
            states: [{ name: 'created' }, { name: 'paid', final: true }],
            attributes: [],
            transitions: [{ id: 'pay', event: 'pay', from: ['created'], to: 'paid' }],
        },
    })
    expect(m.ok(), await m.text()).toBeTruthy()
    const v = await request.post(`/_api/operations/${opId}/validations`, { data: { name: 'auth', order: 0, enabled: true } })
    expect(v.ok(), await v.text()).toBeTruthy()
    const types = async () => ((await (await request.get(`/_api/operations/${opId}/pipeline`)).json()).steps as { type: string }[]).map((s) => s.type)

    await page.goto(`/_ui/operations/${opId}`)
    const pipeline = page.getByRole('region', { name: 'Processing pipeline' })
    await expect(pipeline.getByRole('list', { name: 'Request processing' }).locator('[aria-current="step"]')).toHaveText('Operation pipeline (this one)')

    // Add a binding from the pipeline: it goes after the validation.
    await pipeline.getByRole('button', { name: 'State machine' }).click()
    const dialog = page.getByRole('dialog', { name: 'New state machine binding' })
    await expect(dialog.getByLabel('Event', { exact: true })).toHaveValue('pay')
    await dialog.getByLabel('Instance key', { exact: true }).fill('id')
    await dialog.getByRole('button', { name: 'Create' }).click()
    await expect(dialog).toBeHidden()
    await expect(pipeline.getByText('pay → order[path:id] → .State.order')).toBeVisible()
    expect(await types()).toEqual(['validation', 'state'])

    // Drag it above the validation.
    const from = await centre(pipeline.getByRole('button', { name: 'Drag order' }))
    const to = await centre(pipeline.getByRole('button', { name: 'Drag auth' }))
    await drag(page, from, { x: to.x, y: to.y - 12 })
    await expect.poll(types).toEqual(['state', 'validation'])
})
