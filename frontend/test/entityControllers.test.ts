// @vitest-environment happy-dom
import {readFileSync,readdirSync} from 'node:fs'
import {resolve} from 'node:path'
import {afterEach,beforeEach,expect,test,vi} from 'vitest'
const session = vi.hoisted(()=>({read:vi.fn<()=>Promise<unknown>>()}))
vi.mock('../src/browser/browser-request',async importOriginal=>({...await importOriginal<typeof import('../src/browser/browser-request')>(),readBrowserSession:session.read}))
import {EntityNavigationController} from '../src/browser/controllers/entity-navigation'
import {EntityValuableController,EntityShipClassesController} from '../src/browser/controllers/entity-widgets'
import {EntityContentController} from '../src/browser/controllers/entity-content'
import {registerController} from '../src/browser/controllers/application'
import {entityIdentity,entityISK,readEntityValuable,readEntityShipClasses} from '../src/browser/shared/entity'

const directory = resolve(import.meta.dirname,'fixtures/entities')
const captures:Record<string,string> = Object.fromEntries(readdirSync(directory).filter(name=>name.endsWith('.html')).map(name=>[name.replace('.html',''),readFileSync(resolve(directory,name),'utf8').replace(/<script[\s\S]*?<\/script>/g,'').replace(/<link[^>]*rel="stylesheet"[^>]*>/g,'')]))
const errors = vi.fn(),settle = ()=>vi.isFakeTimers() ? vi.advanceTimersByTimeAsync(0) : new Promise<void>(resolve=>setTimeout(resolve,0))
let fetchMock:ReturnType<typeof vi.fn<typeof fetch>>
class FakeSocket {
  static instances:FakeSocket[] = []
  readyState = 0;onopen:(()=>void)|null = null;onclose:(()=>void)|null = null;onerror:(()=>void)|null = null;onmessage:((event:{data:string})=>void)|null = null;sent:string[] = [];closed = false
  constructor(readonly url:string) {FakeSocket.instances.push(this)}
  send(value:string) {this.sent.push(value)}
  close() {this.readyState = 3;this.closed = true}
  open() {this.readyState = 1;this.onopen?.()}
  disconnect() {this.readyState = 3;this.onclose?.()}
  receive(killmail:unknown,keys:string[]=['attacker.5']) {this.onmessage?.({data:JSON.stringify({channel:'killlist',data:{killmail},routing_keys:keys})})}
}
const valuable = {entries:[{killmail_id:42,ship_type_id:587,ship_name:'Rifter',total_value:2340000000,victim_character_name:'Test Victim',victim_corporation_name:'Test Corp'}]}
const classes = {groups:[{group_id:25,group_name:'Frigate',losses:12},{group_id:26,group_name:'Cruiser',losses:2}]}
function q<T extends Element = HTMLElement>(root:ParentNode,selector:string):T {const value = root.querySelector<T>(selector);if(!value) throw new Error('Missing entity fixture '+selector);return value}
function component(name:string,selector:string) {return q<HTMLElement>(new DOMParser().parseFromString(captures[name],'text/html'),selector).outerHTML}
function markers(html:string,values:Record<string,string>) {for(const [name,value] of Object.entries(values)) html = html.replace(new RegExp(`data-${name}="[^"]*"`),`data-${name}="${value}"`);return html}
function response(path:string):Response {
  const url = new URL(path,location.href),query = url.searchParams
  if(path.includes('/most-valuable')) return Response.json(valuable)
  if(path.includes('/ship-classes')) return Response.json(classes)
  if(path.includes('/tab/character/5/kills')) return new Response(captures['tab-kills'])
  if(path.includes('/tab/character/5/losses')) return new Response(captures['tab-losses-filter'])
  if(path.includes('/tab/character/5/dashboard')) return new Response(captures['tab-dashboard'])
  if(path.includes('/intel/')) return new Response(captures[path.includes('/character/') ? 'character-intel' : 'organization-intel'])
  if(path.includes('/dashboard/')) return new Response(markers(captures[path.includes('/character/') ? 'character-dashboard' : 'organization-dashboard'],{days:query.get('days') ?? '30'}))
  if(path.includes('/top-lists/')) return new Response(captures['top-lists'])
  if(path.includes('/top/')) return new Response(markers(captures['top-period'],{'entity-top-slice':query.get('slice') ?? 'right',days:query.get('days') ?? '7'}))
  if(path.includes('/members/')) return new Response(markers(captures['members-filter'],{page:query.get('page') ?? '1',sort:query.get('sort') ?? 'name',activity:query.get('activity') ?? '0',corp:query.get('corporation_id') ?? '0'}))
  if(path.includes('/corporations/')) return new Response(markers(captures['corporations-sort'],{sort:query.get('sort') ?? 'members',dir:query.get('dir') ?? 'desc'}))
  if(path.includes('/wars/')) return new Response(markers(component('wars','[data-entity-conflicts]'),{sort:query.get('sort') ?? 'recent',page:query.get('page') ?? '1'}))
  if(path.includes('/campaigns/')) return new Response(markers(component('campaigns','[data-entity-conflicts]'),{page:query.get('page') ?? '1'}))
  if(path.includes('/killlist/')) return new Response(markers(query.get('limit') === '100' ? captures['kill-limit'] : query.get('page') === '2' ? captures['kill-page'] : component('kills','#entity-kill-list'),{role:query.get('role') ?? 'kills',page:query.get('page') ?? '1',limit:query.get('limit') ?? '50','ship-group':query.get('ship_group') ?? '0'}))
  if(path.includes('/militia')) return new Response(captures['faction-militia'])
  if(path.includes('/faction/')) return new Response(captures['faction-overview'])
  throw new Error('Unexpected entity request '+path)
}
async function mount(name='character',mode:'all'|'content'|'navigation'|'widgets'='all',prepare?:(root:HTMLElement)=>void) {
  const parsed = new DOMParser().parseFromString(captures[name],'text/html');let root = q<HTMLElement>(parsed,'.entity-page')
  if(mode === 'content') root = q<HTMLElement>(root,'.entity-main')
  else if(mode === 'navigation') for(const child of root.querySelectorAll('[data-controller]')) child.removeAttribute('data-controller')
  else if(mode === 'widgets') {root.removeAttribute('data-controller');root.querySelector('.entity-main')?.removeAttribute('data-controller')}
  const kind = root.dataset.entityKind,id = root.dataset.entityId,tab = root.dataset.entityTab ?? root.querySelector<HTMLElement>('.entity-main')?.dataset.entityTab
  history.replaceState({fixture:'retained'},'',`/${kind}/${id}${tab === 'dashboard' ? '' : '/'+tab}`)
  prepare?.(root);document.body.append(root);await settle();await settle();return root
}
function pendingRequests() {const pending:Array<{path:string;signal:AbortSignal;complete:(response:Response)=>void}> = [];fetchMock.mockImplementation((path,options)=>new Promise(resolve=>pending.push({path:String(path),signal:options!.signal!,complete:resolve})));return pending}
function hide() {window.dispatchEvent(new PageTransitionEvent('pagehide'))}
function show() {const event = new PageTransitionEvent('pageshow');Object.defineProperty(event,'persisted',{value:true});window.dispatchEvent(event)}

test('an explicit feed activates while the account lookup is pending',async()=>{
  session.read.mockImplementation(()=>new Promise(()=>{}))
  const root = await mount('kills')
  expect(root.dataset.entityReady).toBe('true')
  expect(session.read).not.toHaveBeenCalled()
  expect(FakeSocket.instances).toHaveLength(1)
})

test('valuable tab reselection keeps the rendered card and shares pending work',async()=>{
  const root = await mount('character','widgets'),card = q(root,'.valuable-card')
  const pending = pendingRequests()
  const kills = q<HTMLButtonElement>(root,'[data-entity-valuable="kills"]')
  const ships = q<HTMLButtonElement>(root,'[data-entity-valuable="ships"]')
  kills.click()
  expect(pending).toHaveLength(0)
  ships.click();ships.click()
  expect(pending).toHaveLength(1)
  expect(pending[0].signal.aborted).toBe(false)
  kills.click()
  expect(pending[0].signal.aborted).toBe(true)
  pending[0].complete(Response.json({entries:[]}))
  await settle()
  expect(pending).toHaveLength(1)
  expect(q(root,'.valuable-card')).toBe(card)
  expect(q(root,'[data-entity-valuable-content]').hasAttribute('aria-busy')).toBe(false)
})
beforeEach(()=>{for(const [name,controller] of [['entity-navigation',EntityNavigationController],['entity-valuable',EntityValuableController],['entity-classes',EntityShipClassesController],['entity-content',EntityContentController]] as const) registerController(name,controller).handleError = errors;errors.mockClear();session.read.mockReset().mockResolvedValue(null);FakeSocket.instances = [];vi.stubGlobal('WebSocket',FakeSocket);vi.spyOn(window,'matchMedia').mockImplementation(query=>({matches:false,media:query,onchange:null,addListener:()=>{},removeListener:()=>{},addEventListener:()=>{},removeEventListener:()=>{},dispatchEvent:()=>true}));fetchMock = vi.fn<typeof fetch>(async path=>response(String(path)));vi.stubGlobal('fetch',fetchMock);document.cookie = 'ek_prefs=; MaxAge=0; Path=/'})
afterEach(async()=>{vi.useRealTimers();document.body.replaceChildren();await settle();expect(errors.mock.calls.map(call=>String(call[0]))).toEqual([]);vi.unstubAllGlobals();vi.restoreAllMocks();document.cookie = 'ek_prefs=; MaxAge=0; Path=/'})

test('Go scopes keep character SSR, load its supporting widgets and activate intel after preferences',async()=>{const root = await mount();expect(q(root,'.entity-main').dataset.entityTab).toBe('dashboard');expect(q(root,'.valuable-card').getAttribute('href')).toBe('/kill/42');expect(q<HTMLImageElement>(root,'.valuable-ship').width).toBe(256);expect(q(root,'.valuable-isk').textContent).toBe('2.34b');expect(q(root,'[data-entity-ship-summary]').textContent).toBe('2 hull groups · top: Frigate 12 lost');expect(q(root,'[data-entity-intel]').textContent).toContain('Small Gang');expect(FakeSocket.instances).toHaveLength(0)})
test('valuable categories retain usable cards on failure, retry and ignore canceled results',async()=>{const root = await mount('character','widgets'),widget = q(root,'.entity-valuable'),original = q(widget,'.valuable-card'),pending = pendingRequests();q<HTMLButtonElement>(widget,'[data-entity-valuable="ships"]').click();q<HTMLButtonElement>(widget,'[data-entity-valuable="structures"]').click();expect(pending[0].signal.aborted).toBe(true);pending[1].complete(Response.json({error:'Unavailable'},{status:503}));await settle();expect(q(widget,'.valuable-card')).toBe(original);q<HTMLButtonElement>(widget,'[data-entity-valuable-retry]').click();expect(pending[2].path).toContain('dataType=most_valuable_structures');pending[2].complete(Response.json({entries:[]}));await settle();expect(widget.textContent).toContain('Nothing in the last 7d');pending[0].complete(Response.json(valuable));await settle();expect(widget.querySelector('.valuable-card')).toBeNull()})
test('ship classes preserve alphabetic order, source loss/group routes and empty removal',async()=>{const root = await mount('character','widgets');expect([...root.querySelectorAll('.entity-ship-row a')].map(a=>a.getAttribute('href'))).toEqual(['/group/26','/character/5/losses?ship_group=26','/group/25','/character/5/losses?ship_group=25']);root.remove();await settle();fetchMock.mockImplementation(async path=>String(path).includes('/ship-classes') ? Response.json({groups:[]}) : Response.json(valuable));const empty = await mount('character','widgets');expect(empty.querySelector('[data-entity-ship-classes]')).toBeNull()})
test('tab replacement retains persistent portrait/widgets, title/history and hero layout nodes',async()=>{const root = await mount(),portrait = q(root,'[data-entity-portrait]'),valuableCard = q(root,'.valuable-card'),oldMain = q(root,'.entity-main');q<HTMLAnchorElement>(root,'.entity-tabs a[href="/character/5/kills"]').click();await settle();await settle();expect(q(root,'.entity-main')).not.toBe(oldMain);expect(q(root,'[data-entity-portrait]')).toBe(portrait);expect(q(root,'.valuable-card')).toBe(valuableCard);expect(location.pathname).toBe('/character/5/kills');expect(history.state).toMatchObject({fixture:'retained',entityTab:'kills'});expect(document.title).toContain('(Kills)');expect(q(root,'.entity-tabs a[aria-current="page"]').getAttribute('href')).toBe('/character/5/kills');expect(FakeSocket.instances).toHaveLength(1)})
test('return to rendered tab cancels competing tab read and wrong identity cannot commit',async()=>{const root = await mount('character','navigation'),old = q(root,'.entity-main'),pending = pendingRequests();q<HTMLAnchorElement>(root,'.entity-tabs a[href="/character/5/kills"]').click();q<HTMLAnchorElement>(root,'.entity-tabs a[href="/character/5"]').click();expect(pending[0].signal.aborted).toBe(true);pending[0].complete(new Response(captures['tab-kills']));await settle();expect(q(root,'.entity-main')).toBe(old);q<HTMLAnchorElement>(root,'.entity-tabs a[href="/character/5/kills"]').click();pending[1].complete(new Response(captures['tab-kills'].replace('data-entity-id="5"','data-entity-id="6"')));await settle();expect(q(root,'.entity-main')).toBe(old);expect(root.textContent).toContain('Could not load tab');expect(location.pathname).toBe('/character/5')})
test('tab failure retains current content with Retry and modified link clicks remain native',async()=>{const root = await mount('character','navigation'),old = q(root,'.entity-main'),pending = pendingRequests(),link = q<HTMLAnchorElement>(root,'.entity-tabs a[href="/character/5/kills"]');const modified = new MouseEvent('click',{bubbles:true,cancelable:true,ctrlKey:true});link.dispatchEvent(modified);expect(modified.defaultPrevented).toBe(false);expect(pending).toHaveLength(0);link.click();pending[0].complete(new Response('Unavailable',{status:503}));await settle();expect(q(root,'.entity-main')).toBe(old);q<HTMLButtonElement>(root,'[data-entity-navigation-retry]').click();pending[1].complete(new Response(captures['tab-kills']));await settle();await settle();expect(q(root,'.entity-main').dataset.entityTab).toBe('kills')})
test('default tab respects typed preferences and cannot override manual navigation',async()=>{let release:(value:unknown)=>void = ()=>{};session.read.mockImplementation(()=>new Promise(resolve=>release = resolve));document.cookie = 'ek_prefs='+encodeURIComponent(JSON.stringify({defaultTabs:{character:'kills'}}))+'; Path=/';const root = await mount('character','navigation'),pending = pendingRequests();q<HTMLAnchorElement>(root,'.entity-tabs a[href="/character/5/top"]').click();release(null);await settle();expect(pending).toHaveLength(1);expect(pending[0].path).toContain('/top');root.remove()})
test('Back on the same tab reloads changed ship-group query instead of treating it as unchanged',async()=>{const root = await mount('kills','navigation'),pending = pendingRequests();history.replaceState({},'','/character/5/kills?ship_group=26');window.dispatchEvent(new PopStateEvent('popstate'));expect(pending).toHaveLength(1);expect(pending[0].path).toContain('ship_group=26');expect(pending[0].path).toContain('/tab/character/5/kills');root.remove()})
test('portrait dialog switches legacy/current and cleans up on hide',async()=>{const root = await mount('character','navigation',root=>root.dataset.oldPortrait = 'true');q<HTMLButtonElement>(root,'[data-entity-portrait]').click();const dialog = q<HTMLDialogElement>(document.body,'.entity-image-dialog'),image = q<HTMLImageElement>(dialog,'img');expect(dialog.open).toBe(true);expect(image.src).toContain("size=512");expect(image.hasAttribute("width")).toBe(false);q<HTMLButtonElement>(dialog,'.entity-image-choices button:last-child').click();expect(new URL(image.src).pathname).toBe('/images/oldcharacters/5');q<HTMLButtonElement>(dialog,'.entity-image-choices button:first-child').click();expect(image.src).toContain('size=512');hide();expect(document.querySelector('.entity-image-dialog')).toBeNull()})
test('space image errors become the original fallback but other entity images are retained',async()=>{const root = await mount('character','navigation'),space = document.createElement('img'),portrait = q<HTMLImageElement>(root,'[data-entity-portrait] img');space.src = '/images/systems/30000142?size=32';root.append(space);space.dispatchEvent(new Event('error'));expect(space.isConnected).toBe(false);expect(q(root,'.image-fallback').textContent).toBe('◎');portrait.dispatchEvent(new Event('error'));expect(portrait.isConnected).toBe(true)})
test('character dashboard and intel periods cancel old reads without blanking existing stats',async()=>{const root = await mount('character','content'),stats = q(root,'.entity-dashboard-content'),pending = pendingRequests();q<HTMLButtonElement>(root,'[data-entity-period="30"]').click();q<HTMLButtonElement>(root,'[data-entity-period="14"]').click();expect(pending).toHaveLength(4);expect(pending[0].signal.aborted).toBe(true);expect(pending[1].signal.aborted).toBe(true);expect(q(root,'.entity-dashboard-content')).toBe(stats);pending[3].complete(new Response(markers(captures['character-dashboard'],{days:'14'})));pending[2].complete(new Response(captures['character-intel']));await settle();expect(q(root,'.entity-dashboard-content').dataset.days).toBe('14');expect(q(root,'[data-entity-intel]').textContent).toContain('Small Gang')})
test('organization intel can arrive after replacement stats and populate fresh slots',async()=>{const pending = pendingRequests(),root = await mount('alliance','content');expect(pending).toHaveLength(1);q<HTMLButtonElement>(root,'[data-entity-period="30"]').click();pending[1].complete(new Response(captures['organization-dashboard']));await settle();pending[0].complete(new Response(captures['organization-intel']));await settle();expect(q(root,'[data-entity-intel-slot="active"] [data-entity-intel-section]').dataset.entityIntelSection).toBe('active');expect(root.querySelectorAll('[data-entity-intel-section]')).toHaveLength(3)})
test('top slices load every Go-defined period independently, including hour fractions',async()=>{const root = await mount('top','content'),pending = pendingRequests();q<HTMLButtonElement>(root,'[data-entity-top-slice="right"] [data-top-period="0.25"]').click();q<HTMLButtonElement>(root,'[data-entity-top-slice="left"] [data-top-period="14"]').click();expect(pending).toHaveLength(2);expect(pending[0].path).toContain('days=0.25');expect(pending[1].path).toContain('days=14');expect(pending[0].signal.aborted).toBe(false);pending[0].complete(new Response(captures['top-period']));await settle();expect(q(root,'[data-entity-top-slice="right"]').dataset.days).toBe('0.25')})
test('rapid member controls combine pending sort/activity/corporation and reject stale bodies',async()=>{const root = await mount('members','content'),original = q(root,'[data-entity-members]'),pending = pendingRequests();q<HTMLButtonElement>(root,'[data-member-sort="last_active"]').click();q<HTMLButtonElement>(root,'[data-member-activity="7"]').click();q<HTMLButtonElement>(root,'[data-member-corp="7"]').click();expect(pending).toHaveLength(3);expect(pending.slice(0,2).every(read=>read.signal.aborted)).toBe(true);expect(pending[2].path).toBe('/_fragments/entity/members/alliance/5?page=1&sort=last_active&activity=7&corporation_id=7');pending[2].complete(new Response(captures['members-filter']));await settle();expect(q(root,'[data-entity-members]')).not.toBe(original);pending[0].complete(new Response(component('members','[data-entity-members]')));await settle();expect(q(root,'[data-entity-members]').dataset.corp).toBe('7')})
test('corporation dropdown supports search, outside dismissal and Escape focus',async()=>{const root = await mount('members','content'),filter = q<HTMLDetailsElement>(root,'.entity-corp-filter'),input = q<HTMLInputElement>(filter,'[data-corp-search]');filter.open = true;filter.dispatchEvent(new Event('toggle'));input.value = 'missing';input.dispatchEvent(new InputEvent('input',{bubbles:true}));expect(q<HTMLElement>(filter,'[data-member-corp="7"]').hidden).toBe(true);input.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));expect(filter.open).toBe(false);expect(document.activeElement).toBe(q(filter,'summary'));filter.dispatchEvent(new Event('toggle'));expect(input.value).toBe('');filter.open = true;document.body.dispatchEvent(new MouseEvent('click',{bubbles:true}));expect(filter.open).toBe(false)})
test('corporation and war sort fragments keep existing rows on failure and retry',async()=>{const root = await mount('corporations','content'),original = q(root,'[data-entity-corporations]'),pending = pendingRequests();q<HTMLButtonElement>(root,'[data-corp-sort="name"]').click();expect(pending[0].path).toBe('/_fragments/entity/corporations/5?sort=name&dir=asc');pending[0].complete(new Response('Unavailable',{status:503}));await settle();expect(q(root,'[data-entity-corporations]')).toBe(original);q<HTMLButtonElement>(root,'[data-entity-content-retry]').click();pending[1].complete(new Response(captures['corporations-sort']));await settle();expect(q(root,'[data-entity-corporations]').dataset.sort).toBe('name');root.remove();await settle();fetchMock.mockImplementation(async path=>response(String(path)));const wars = await mount('wars','content');q<HTMLButtonElement>(wars,'[data-war-sort="isk"]').click();await settle();expect(q(wars,'[data-entity-conflicts]').dataset.sort).toBe('isk')})
test('campaign pagination checks returned kind/id/type/page',async()=>{const root = await mount('campaigns','content'),pending = pendingRequests(),original = q(root,'[data-entity-conflicts]');q<HTMLButtonElement>(root,'[data-conflict-page="2"]').click();expect(pending[0].path).toBe('/_fragments/entity/campaigns/alliance/5?page=2');pending[0].complete(new Response(component('campaigns','[data-entity-conflicts]')));await settle();expect(q(root,'[data-entity-conflicts]')).toBe(original);expect(root.textContent).toContain('Could not load campaigns')})
test('achievement status/category filters retain cards and show source empty state',async()=>{const root = await mount('achievements','content'),card = q(root,'.achievement-card');q<HTMLButtonElement>(root,'[data-achievement-status="completed"]').click();expect(card.hidden).toBe(true);expect(q(root,'.achievement-empty').hidden).toBe(false);q<HTMLButtonElement>(root,'[data-achievement-status="all"]').click();q<HTMLButtonElement>(root,'[data-achievement-category="Combat"]').click();expect(card.hidden).toBe(false);q<HTMLButtonElement>(root,'[data-achievement-category="Combat"]').click();expect(q(root,'[data-achievement-category=""]').classList.contains('active')).toBe(true);expect(q(root,'.achievement-card')).toBe(card)})
test('opaque kill cursors, page/limit replacement and stale identity checks use actual Go markers',async()=>{const root = await mount('kills','content'),pending = pendingRequests();q<HTMLButtonElement>(root,'[data-kill-page="2"]').click();expect(pending[0].path).toContain('after=9007199254740993');pending[0].complete(new Response(captures['kill-page']));await settle();expect(q(root,'#entity-kill-list').dataset.page).toBe('2');q<HTMLButtonElement>(root,'[data-entity-kill-limit="100"]').click();expect(pending[1].path).not.toContain('after=');pending[1].complete(new Response(captures['kill-limit']));await settle();expect(q(root,'#entity-kill-list').dataset.limit).toBe('100')})
test('entity numbered jumps stay within a bounded offset and preserve real cursor shortcuts',async()=>{
  const root = await mount('kills','content',root=>{
    const list = q(root,'#entity-kill-list'),pager = q(list,'.kill-pager')
    list.dataset.totalPages = '9815'
    for(const n of [10,9815]) {
      const shortcut = document.createElement('button');shortcut.dataset.killPage = String(n);shortcut.textContent = String(n);pager.append(shortcut)
    }
  })
  const pending = pendingRequests()
  const distant = q<HTMLButtonElement>(root,'[data-kill-page="9815"]')
  expect(distant.disabled).toBe(true)
  expect(distant.textContent).toBe('9815')
  distant.click()
  expect(pending).toHaveLength(0)
  expect(q<HTMLButtonElement>(root,'[data-kill-page="10"]').disabled).toBe(true)
  root.remove();await settle()
  const small = await mount('kills','content',root=>{
    const list = q(root,'#entity-kill-list'),shortcut = document.createElement('button')
    list.dataset.totalPages = '10';shortcut.dataset.killPage = '10';q(list,'.kill-pager').append(shortcut)
  })
  q<HTMLButtonElement>(small,'[data-kill-page="10"]').click()
  expect(pending[0].path).toContain('page=10')
  expect(pending[0].path).not.toContain('after=')
  small.remove()
})

test('a large feed crosses page 20 by cursor and can return using the prior cursor',async()=>{
  const root = await mount('kills','content',root=>{
    const list = q(root,'#entity-kill-list')
    list.dataset.page = '19';list.dataset.totalPages = '9815';list.dataset.nextCursor = '9801'
    for(const button of list.querySelectorAll<HTMLElement>('[data-kill-page="2"]')) button.dataset.killPage='20'
  }),pending = pendingRequests()
  function page(number:number,nextCursor:string) {
    const body = new DOMParser().parseFromString(captures['kill-page'],'text/html'),list = q(body,'#entity-kill-list')
    list.dataset.page = String(number);list.dataset.totalPages = '9815';list.dataset.nextCursor = nextCursor
    list.querySelectorAll<HTMLElement>('[data-kill-page]').forEach(button=>button.dataset.killPage=button.getAttribute('aria-label')==='Previous page'?String(number-1):String(number+1))
    return new Response(list.outerHTML)
  }
  q<HTMLButtonElement>(root,'[data-kill-page="20"]').click()
  expect(pending[0].path).toContain('after=9801')
  pending[0].complete(page(20,'9701'));await settle()
  q<HTMLButtonElement>(root,'[data-kill-page="21"]').click()
  expect(pending[1].path).toContain('after=9701')
  pending[1].complete(page(21,'9601'));await settle()
  q<HTMLButtonElement>(root,'[data-kill-page="20"]').click()
  expect(pending[2].path).toContain('after=9801')
})

test('alliance member fragments can retain the options while changing the selected filter',async()=>{
  const root = await mount('members','content',root=>q(root,'.entity-corp-filter-list').dataset.memberPickerVersion='fixture-version')
  const picker = q(root,'.entity-corp-filter-list'),choice = q<HTMLButtonElement>(picker,'[data-corp-name]'),pending = pendingRequests()
  choice.hidden = true
  const activity = q<HTMLButtonElement>(root,'[data-member-activity="30"]')
  activity.click()
  expect(pending[0].path).toContain('picker=fixture-version')
  const next = new DOMParser().parseFromString(captures['members-filter'],'text/html'),members = q(next,'[data-entity-members]')
  members.dataset.page = '1';members.dataset.sort = 'name';members.dataset.activity = '30';members.dataset.corp = '0'
  const slot = document.createElement('div');slot.dataset.memberRetainPicker='fixture-version'
  q(members,'.entity-corp-filter-list').replaceWith(slot)
  pending[0].complete(new Response(members.outerHTML));await settle()
  expect(q(root,'.entity-corp-filter-list')).toBe(picker)
  expect(choice.hidden).toBe(false)
  const updated = q<HTMLButtonElement>(root,'[data-member-sort="security_status"]')
  updated.click();members.dataset.sort='security_status';slot.dataset.memberRetainPicker='wrong'
  pending[1].complete(new Response(members.outerHTML));await settle()
  expect(q(root,'.entity-corp-filter-list')).toBe(picker)
  expect(root.textContent).toContain('Could not load members')
})

test('live feed subscribes to source topics, respects role/group and coalesces refreshes',async()=>{vi.useFakeTimers();const root = await mount('kills','content'),socket = FakeSocket.instances[0],pending = pendingRequests();socket.open();expect(socket.sent).toEqual([JSON.stringify({action:'subscribe',topics:['victim.5','attacker.5']})]);q(root,'#entity-kill-list').dataset.shipGroup = '25';socket.receive({killmail_id:42,ship_group_id:25},['victim.5']);socket.receive({killmail_id:43,ship_group_id:26});await vi.advanceTimersByTimeAsync(300);expect(pending).toHaveLength(0);socket.receive({killmail_id:43,ship_group_id:25});socket.receive({killmail_id:44,ship_group_id:25});await vi.advanceTimersByTimeAsync(251);expect(pending).toHaveLength(1);expect(q(root,'.kill-live-dot').classList.contains('connected')).toBe(true);root.remove()})
test('arrivals during a pending read retain the new-kills count until a later successful refresh',async()=>{vi.useFakeTimers();const root = await mount('kills','content'),socket = FakeSocket.instances[0],pending = pendingRequests();socket.open();socket.receive({killmail_id:42});await vi.advanceTimersByTimeAsync(251);socket.receive({killmail_id:43});expect(q(root,'.new-kills span').textContent).toBe('1');pending[0].complete(response(pending[0].path));await settle();expect(q(root,'.new-kills').hidden).toBe(false);q<HTMLButtonElement>(root,'.new-kills').click();pending[1].complete(response(pending[1].path));await settle();expect(q(root,'.new-kills').hidden).toBe(true)})
test('live reconnect and time timers stop on hide/disconnect and resume once',async()=>{vi.useFakeTimers();const root = await mount('kills','content'),socket = FakeSocket.instances[0];socket.open();socket.disconnect();await vi.advanceTimersByTimeAsync(1001);expect(FakeSocket.instances).toHaveLength(2);hide();await vi.advanceTimersByTimeAsync(60000);expect(FakeSocket.instances).toHaveLength(2);show();expect(FakeSocket.instances).toHaveLength(3);root.remove();await settle();await vi.advanceTimersByTimeAsync(60000);expect(FakeSocket.instances).toHaveLength(3)})
test('top sidebar is lazy on phones and responsive resize starts only one read',async()=>{const root = await mount('kills','content');expect(fetchMock.mock.calls).toHaveLength(0);const pending = pendingRequests();vi.mocked(window.matchMedia).mockImplementation(query=>({matches:true,media:query,onchange:null,addListener:()=>{},removeListener:()=>{},addEventListener:()=>{},removeEventListener:()=>{},dispatchEvent:()=>true}));window.dispatchEvent(new Event('resize'));window.dispatchEvent(new Event('resize'));expect(pending).toHaveLength(1);pending[0].complete(new Response(captures['top-lists']));await settle();expect(q(root,'.entity-top-lists-body').textContent).toContain('Target');window.dispatchEvent(new Event('resize'));expect(pending).toHaveLength(1)})
test('faction overview starts independent militia read and accepts its empty success',async()=>{const root = await mount('faction','content');await settle();expect(q(root,'.entity-faction-overview').textContent).toContain('Warzone');expect(root.querySelector('[data-faction-militia]')).toBeNull();expect(root.querySelector('[data-section-error]')).toBeNull()})
test('militia failure is visible in its initially hidden slot and remains retryable',async()=>{fetchMock.mockImplementation(async path=>String(path).includes('/militia') ? new Response('Unavailable',{status:503}) : response(String(path)));const root = await mount('faction','content');await settle();const slot = q<HTMLElement>(root,'[data-faction-militia]');expect(slot.hidden).toBe(false);expect(slot.textContent).toContain('Could not load militia');fetchMock.mockImplementation(async path=>response(String(path)));q<HTMLButtonElement>(slot,'[data-entity-content-retry]').click();await settle();expect(root.querySelector('[data-faction-militia]')).toBeNull()})
test('detach cancels all owned tab work; late bodies cannot mutate the cached scope',async()=>{const pending = pendingRequests(),root = await mount('alliance','content');root.remove();await settle();expect(pending[0].signal.aborted).toBe(true);pending[0].complete(new Response(captures['organization-intel']));await settle();expect(root.querySelector('[data-entity-intel-section]')).toBeNull();expect(FakeSocket.instances).toHaveLength(0)})
test('JSON boundary guards exclude invalid routes/counts and preserve source compact formatting',()=>{expect(readEntityValuable({entries:[...valuable.entries,{killmail_id:'42',ship_type_id:587,total_value:1}]})).toHaveLength(1);expect(()=>readEntityValuable('bad')).toThrow('Invalid');expect(readEntityShipClasses({groups:[...classes.groups,{group_id:0,group_name:'bad',losses:1}]})).toHaveLength(2);expect(entityISK(1500)).toBe('1,500');expect(entityISK(1e9)).toBe('1.00b');const root = document.createElement('div');root.dataset.entityKind = 'character';root.dataset.entityId = '5';expect(entityIdentity(root).api).toBe('/api/entity/character/5');root.dataset.entityKind = 'ship';expect(()=>entityIdentity(root)).toThrow('Invalid')})
