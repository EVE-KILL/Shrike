// @vitest-environment happy-dom
import {readFileSync} from 'node:fs'
import {resolve} from 'node:path'
import {afterEach,beforeEach,expect,test,vi} from 'vitest'
import {BattleCompositionController} from '../src/browser/battle-composition'
import {BattleReplayController} from '../src/browser/battle-replay'
import {BattleDetailController} from '../src/browser/battle-detail'
import {BattleGeneratorController} from '../src/browser/battle-generator'
import {BattlesController} from '../src/browser/battles'
import {registerController} from '../src/browser/controllers/application'
import {iconHref} from '../src/browser/icon-hrefs'
import {readComposition,readReplaySource} from '../src/browser/shared/battle-model'
import {readGeneratorPreview,readGeneratorEntities} from '../src/browser/shared/battle-generator-model'
import type {GoMapOptions} from '../src/utils/map/goFrontendCanvas'

vi.mock('../src/browser/date-time-picker',()=>({initializeDateTimePickers:vi.fn()}))
vi.mock('../src/browser/search-picker',()=>({initializeSearchPickers:vi.fn(),updateSearchPicker:vi.fn(),closeSearchPickers:vi.fn()}))
const maps=vi.hoisted(()=>({create:vi.fn()}))
vi.mock('../src/browser/map-canvas',()=>({createGoMap:maps.create}))
const names=['composition','replay','detail','generator','list','map','kills','timeline','preview'] as const
const markup=Object.fromEntries(names.map(name=>[name,readFileSync(resolve(import.meta.dirname,'fixtures/battles',name+'.html'),'utf8')]))
const settle=()=>new Promise<void>(resolve=>setTimeout(resolve,0)),errors=vi.fn()
let fetchMock:ReturnType<typeof vi.fn<typeof fetch>>,frames:Map<number,FrameRequestCallback>,frameID:number
const observer={observe:vi.fn(),disconnect:vi.fn(),unobserve:vi.fn()}
function q<T extends Element=HTMLElement>(root:ParentNode,selector:string):T{const node=root.querySelector<T>(selector);if(!node)throw Error('Missing battle fixture '+selector);return node}
async function mount(name:typeof names[number],controller:string,prepare?:(root:HTMLElement)=>void){document.body.innerHTML=markup[name];const root=q<HTMLElement>(document.body,':scope > *');
 // happy-dom loses table rows inside templates when parsing an enclosing section.
 for(const match of markup[name].matchAll(/<template ([^>]+)>([\s\S]*?)<\/template>/g)){const attribute=match[1].trim().split(/\s/)[0];const template=root.querySelector<HTMLTemplateElement>('['+attribute+']');if(template)template.innerHTML=match[2];}
 root.dataset.controller=controller;prepare?.(root);await settle();await settle();return root}
function input(root:ParentNode,selector:string,value:string,event='input'){const node=q<HTMLInputElement|HTMLSelectElement>(root,selector);node.value=value;node.dispatchEvent(new Event(event,{bubbles:true}));return node}
function hide(){window.dispatchEvent(new PageTransitionEvent('pagehide'))}
function show(){const event=new PageTransitionEvent('pageshow');Object.defineProperty(event,'persisted',{value:true});window.dispatchEvent(event)}
function pendingReads(){const pending:Array<{path:string;signal:AbortSignal;options:RequestInit;complete:(response:Response)=>void}>=[];fetchMock.mockImplementation((path,options)=>new Promise(resolve=>pending.push({path:String(path),signal:options!.signal!,options:options!,complete:resolve})));return pending}
const entityData={alliances:[{id:70121,name:'Red Alliance',type:'alliance'},{id:70122,name:'Blue Alliance',type:'alliance'}],corporations:[{id:70113,name:'Independent',type:'corporation'}],factions:[]}
function mutateData(root:HTMLElement,selector:string,change:(value:Record<string,unknown>)=>void){const script=q(root,selector),raw:Record<string,unknown>=JSON.parse(script.textContent!);change(raw);script.textContent=JSON.stringify(raw)}
const fragment=(text:string)=>`<div data-battle-fragment>${text}</div>`
const results=(text:string)=>`<div data-battles-chips></div><div data-battles-results>${text}</div>`
const kills=(id=99,cursor='next')=>`<div id="kill-list" data-page="2" data-limit="100" data-next-cursor="${cursor}"><div class="kill-row" data-fixture-row="${id}"></div><button data-kill-page="3">Next</button><button data-kill-limit="100">100</button></div>`
beforeEach(()=>{
 for(const [name,controller]of [['battle-composition',BattleCompositionController],['battle-replay',BattleReplayController],['battle-detail',BattleDetailController],['battle-generator',BattleGeneratorController],['battles',BattlesController]] as const)registerController(name,controller).handleError=errors
 errors.mockClear();history.replaceState(null,'','/battle/1172169');frames=new Map();frameID=0
 vi.stubGlobal('requestAnimationFrame',(callback:FrameRequestCallback)=>{frames.set(++frameID,callback);return frameID});vi.stubGlobal('cancelAnimationFrame',(id:number)=>frames.delete(id));vi.stubGlobal('ResizeObserver',class{observe=observer.observe;disconnect=observer.disconnect;unobserve=observer.unobserve})
 fetchMock=vi.fn<typeof fetch>(async path=>String(path)==='/auth/me'?Response.json({user:{characterId:4242}}):String(path).endsWith('/entities')?Response.json(entityData):String(path).endsWith('/preview')?new Response(markup.preview):Response.json({}));vi.stubGlobal('fetch',fetchMock)
 maps.create.mockImplementation(()=>({setData:vi.fn(),setBattleSystems:vi.fn(),setRegion:vi.fn(),destroy:vi.fn()}))
})
afterEach(async()=>{vi.useRealTimers();document.body.replaceChildren();await settle();expect(errors.mock.calls.map(call=>String(call[0]))).toEqual([]);vi.unstubAllGlobals();vi.restoreAllMocks();maps.create.mockClear()})

test('composition keeps server image nodes until controls change; search, reset and views agree',async()=>{
 let image:HTMLImageElement|undefined;const root=await mount('composition','battle-composition',root=>{image=q<HTMLImageElement>(root,'[data-battle-composition-individuals] img')});expect(q(root,'[data-battle-composition-individuals] img')).toBe(image)
 input(root,'[data-battle-composition-search]','No such pilot');expect(q(root,'[data-battle-composition-count]').textContent).toBe('0 pilots');expect(q(root,'[data-battle-composition-empty]').hidden).toBe(false)
 q<HTMLButtonElement>(root,'[data-battle-composition-reset]').click();expect(q(root,'[data-battle-composition-individuals]').children.length).toBeGreaterThan(0)
 q<HTMLButtonElement>(root,'[data-battle-composition-view="by_ship"]').click();expect(q(root,'[data-battle-individual-table]').hidden).toBe(true);expect(q(root,'[data-battle-aggregate-table]').hidden).toBe(false);expect(q(root,'[data-battle-composition-aggregates]').children.length).toBeGreaterThan(0)
 q<HTMLButtonElement>(root,'[data-battle-composition-view="by_group"]').click();expect(q(root,'[data-battle-composition-count]').textContent).toContain('ship groups')
})
test('composition sorts both directions, filters losses, renders names as text and expands in batches',async()=>{
 const rows=Array.from({length:501},(_,i)=>({rank:i,character_id:i+1,character_name:i===500?'<script>not markup</script>':'Pilot '+i,corporation_name:'Corp',ship_name:'Rifter',ship_type_id:587,ship_group_id:25,deaths:i%2,isk_lost:i,damage_done:i,damage_taken:i}));const root=await mount('composition','battle-composition',root=>mutateData(root,'#battle-composition-data',raw=>{raw.teams=[{individuals:rows}]}))
 input(root,'[data-battle-composition-search]','');expect(q(root,'[data-battle-composition-individuals]').children).toHaveLength(500);const retained=q(root,'[data-battle-composition-individuals] img');q<HTMLButtonElement>(root,'[data-battle-composition-more]').click();expect(q(root,'[data-battle-composition-individuals] img')).toBe(retained);expect(q(root,'[data-battle-composition-individuals]').children).toHaveLength(501);expect(q(root,'[data-battle-pilot-link]').textContent).toBe('<script>not markup</script>');expect(root.querySelector('[data-battle-composition-individuals] script')).toBeNull()
 const sort=q<HTMLButtonElement>(root,'[data-battle-sort-view="individuals"][data-battle-composition-sort="isk_lost"]');sort.click();sort.click();expect(q(root,'[data-battle-pilot-link]').textContent).toBe('Pilot 0');const loss=q<HTMLInputElement>(root,'[data-battle-composition-loss]');loss.checked=true;loss.dispatchEvent(new Event('change',{bubbles:true}));expect(q(root,'[data-battle-composition-count]').textContent).toBe('250 pilots')
})
test('composition and replay icons switch correctly from individually cached SVG files',async()=>{
 const composition=await mount('composition','battle-composition',root=>{for(const use of root.querySelectorAll('[data-battle-composition-sort] use'))use.setAttribute('href','/assets/lucide/chevrons-up-down.svg#icon')});const sort=q<HTMLButtonElement>(composition,'[data-battle-sort-view="individuals"][data-battle-composition-sort="isk_lost"]');sort.click();expect(q(sort,'use').getAttribute('href')).toBe(iconHref('chevron-down'));sort.click();expect(q(sort,'use').getAttribute('href')).toBe(iconHref('chevron-up'));
 const replay=await mount('replay','battle-replay',root=>{replayData(root);q(root,'[data-replay-play] use').setAttribute('href','/assets/lucide/play.svg#icon')});const play=q<HTMLButtonElement>(replay,'[data-replay-play]');play.click();expect(q(play,'use').getAttribute('href')).toBe(iconHref('pause'));play.click();expect(q(play,'use').getAttribute('href')).toBe(iconHref('play'));
})
test('battle boundaries discard invalid rows and reject impossible replay dates',()=>{
 expect(readComposition({teams:[{individuals:[null,{isk_lost:Infinity,character_name:7}]}]}).teams[0]?.individuals).toMatchObject([{isk_lost:0,character_name:''}]);expect(()=>readReplaySource({start:1e50,end:2e50})).toThrow('unavailable');expect(()=>readGeneratorPreview({teams:[]})).toThrow('unavailable');expect(readGeneratorEntities({...entityData,factions:[{id:500001,type:'faction',name:'Caldari'},null]}).factions).toHaveLength(1)
})
function replayData(root:HTMLElement){q<HTMLInputElement>(root,'[data-replay-time]').min=String(Date.parse('2026-10-08T00:00:00Z'));q<HTMLInputElement>(root,'[data-replay-time]').max=String(Date.parse('2026-10-08T00:01:00Z'));mutateData(root,'#battle-replay-data',raw=>{const start=Date.parse('2026-10-08T00:00:00Z');raw.start=start;raw.end=start+60000;raw.time=start;raw.selected=null;raw.team_entities=[{corps:[1],alliances:[]},{corps:[2],alliances:[]}];raw.landmarks=[{id:1,name:'Sun',solar_system_id:31001855,group_id:6,x:0,y:0,z:0},{id:2,name:'Planet',solar_system_id:31001855,group_id:7,x:1e10,y:0,z:1e10}];raw.kills=[{killmail_id:1,killmail_time:new Date(start+1000).toISOString(),solar_system_id:31001855,victim_corporation_id:1,ship_type_id:587,ship_name:'Rifter',position_x:0,position_y:0,position_z:0,total_value:1e7},{killmail_id:2,killmail_time:new Date(start+2000).toISOString(),solar_system_id:31001855,victim_corporation_id:2,ship_group_id:30,ship_name:'Titan',position_x:null,position_y:null,position_z:null,total_value:1e11}]})}
function frame(now:number){const pending=[...frames.values()];frames.clear();for(const callback of pending)callback(now)}
test('replay is idle without animation work, plays at speed, scrubs and stops cleanly at the end',async()=>{
 const root=await mount('replay','battle-replay',replayData),slider=q<HTMLInputElement>(root,'[data-replay-time]'),start=Number(slider.value);expect(frames.size).toBe(0);q<HTMLButtonElement>(root,'[data-replay-play]').click();expect(frames.size).toBe(1);frame(performance.now()+100);expect(Number(slider.value)).toBeGreaterThan(start);expect(q(root,'[data-replay-occurred]').textContent).toBe('2');input(root,'[data-replay-speed]','300','change');expect(q(root,'[data-replay-speed-label]').textContent).toContain('300×');input(root,'[data-replay-time]',String(start+30000));expect(frames.size).toBe(0);expect(q(root,'[data-replay-playing-label]').textContent).toContain('paused');q<HTMLButtonElement>(root,'[data-replay-play]').click();frame(performance.now()+250);expect(Number(slider.value)).toBe(start+60000);expect(frames.size).toBe(0);q<HTMLButtonElement>(root,'[data-replay-restart]').click();expect(Number(slider.value)).toBe(start)
})
test('replay retains feed nodes, distinguishes missing coordinates, and handles layer/selection controls',async()=>{
 const root=await mount('replay','battle-replay',replayData),start=Number(q<HTMLInputElement>(root,'[data-replay-time]').value);input(root,'[data-replay-time]',String(start+3000));const row=q<HTMLButtonElement>(root,'[data-replay-kill="1"]');input(root,'[data-replay-time]',String(start+4000));expect(q(root,'[data-replay-kill="1"]')).toBe(row);row.click();expect(q(root,'[data-replay-focus]').hidden).toBe(false);q<HTMLButtonElement>(root,'[data-replay-focus]').click();expect(q(root,'[data-replay-plot]').getAttribute('viewBox')).toContain('0.0001');q<HTMLButtonElement>(root,'[data-replay-fit-system]').click();expect(q(root,'[data-replay-orbits]').children.length).toBe(1);const layer=q<HTMLInputElement>(root,'[data-replay-layer][name="orbits"]');layer.checked=false;layer.dispatchEvent(new Event('change',{bubbles:true}));expect(q(root,'[data-replay-orbits]').children.length).toBe(0);q<HTMLButtonElement>(root,'[data-replay-kill="2"]').click();expect(q(root,'[data-replay-position-unavailable]').hidden).toBe(false);expect(q(root,'[data-replay-focus]').hidden).toBe(true);expect(q(root,'[data-replay-big]').hidden).toBe(false)
})
test('replay releases pointer capture and animation on pagehide and observer on detach',async()=>{
 const root=await mount('replay','battle-replay',replayData),plot=q<SVGSVGElement>(root,'[data-replay-plot]');plot.setPointerCapture=vi.fn();plot.hasPointerCapture=vi.fn(()=>true);plot.releasePointerCapture=vi.fn();vi.spyOn(plot,'getBoundingClientRect').mockReturnValue(new DOMRect(0,0,600,400));const before=plot.getAttribute('viewBox');plot.dispatchEvent(new PointerEvent('pointerdown',{bubbles:true,pointerId:7,button:0,clientX:100,clientY:100}));plot.dispatchEvent(new PointerEvent('pointermove',{bubbles:true,pointerId:7,clientX:130,clientY:140}));expect(plot.getAttribute('viewBox')).not.toBe(before);q<HTMLButtonElement>(root,'[data-replay-play]').click();hide();expect(frames.size).toBe(0);expect(plot.releasePointerCapture).toHaveBeenCalledWith(7);root.remove();await settle();expect(observer.disconnect).toHaveBeenCalled()
})

test('detail supersedes tabs, preserves header images and old content on invalid fragments, and retries',async()=>{
 const root=await mount('detail','battle-detail'),header=q(root,'#battle-header-data'),pending=pendingReads(),content=q(root,'[data-battle-content]');q<HTMLAnchorElement>(root,'[data-battle-tab-link="composition"]').click();q<HTMLAnchorElement>(root,'[data-battle-tab-link="timeline"]').click();expect(pending[0].signal.aborted).toBe(true);pending[1].complete(new Response(fragment('Current timeline')));await settle();pending[0].complete(new Response(fragment('Stale composition')));await settle();expect(content.textContent).toBe('Current timeline');expect(q(root,'#battle-header-data')).toBe(header);q<HTMLAnchorElement>(root,'[data-battle-tab-link="intel"]').click();pending[2].complete(new Response('<div>Missing marker</div>'));await settle();expect(content.textContent).toContain('Current timeline');expect(content.textContent).toContain('Battle section is unavailable');q<HTMLButtonElement>(root,'[data-battle-retry="tab"]').click();pending[3].complete(new Response(fragment('Recovered intel')));await settle();expect(content.textContent).toBe('Recovered intel');expect(content.hasAttribute('aria-busy')).toBe(false)
})
test('detail filters restore focus, reset pagination, preserve metric state and honor Back',async()=>{
 history.replaceState(null,'','/battle/1172169/timeline?page=2&after=old');const root=await mount('timeline','battle-detail'),pending=pendingReads(),filter=q<HTMLSelectElement>(root,'[data-battle-filters] select'),measure=q<HTMLSelectElement>(root,'[data-battle-measure]');input(root,'[data-battle-measure]','isk','change');filter.focus();filter.value=filter.options[1].value;filter.dispatchEvent(new Event('change',{bubbles:true}));expect(location.search).not.toContain('page=');expect(location.search).not.toContain('after=');const doc=new DOMParser().parseFromString(markup.timeline,'text/html');pending[0].complete(new Response(q(doc,'[data-battle-fragment]').outerHTML));await settle();expect(document.activeElement?.getAttribute('name')).toBe(filter.name);expect(q<HTMLSelectElement>(root,'[data-battle-measure]').value).toBe(measure.value);history.replaceState(null,'','/battle/1172169');window.dispatchEvent(new PopStateEvent('popstate'));pending[1].complete(new Response(fragment('Back summary')));await settle();expect(root.dataset.battleTab).toBe('summary')
})
test('detail respects SSR kill paging limits and cursor, retains failures, and cancels reads on pagehide',async()=>{
 history.replaceState(null,'','/battle/1172169/kills');const root=await mount('kills','battle-detail',root=>{const list=q<HTMLElement>(root,'#kill-list');list.dataset.page='2';list.dataset.limit='100';list.dataset.nextCursor='cursor2';const feed=q(root,'[data-battle-killfeed]');const button=document.createElement('button');button.dataset.killPage='3';feed.append(button)}),pending=pendingReads(),feed=q(root,'[data-battle-killfeed]');q<HTMLButtonElement>(root,'[data-kill-page="3"]').click();expect(pending[0].path).toContain('page=3&limit=100&after=cursor2');pending[0].complete(new Response('Failed',{status:503}));await settle();expect(q(root,'#kill-list')).toBeTruthy();expect(feed.textContent).toContain('Unable to load battle losses');q<HTMLButtonElement>(root,'[data-battle-retry="kill"]').click();pending[1].complete(new Response(kills(100,'cursor3')));await vi.waitFor(()=>expect(root.querySelector('[data-fixture-row="100"]')).not.toBeNull());expect(q(root,'[data-fixture-row="100"]')).toBeTruthy();q<HTMLButtonElement>(root,'[data-kill-limit="100"]').click();expect(pending[2].path).not.toContain('after=');hide();expect(pending[2].signal.aborted).toBe(true);expect(feed.hasAttribute('aria-busy')).toBe(false);show();expect(pending.at(-1)?.path).toContain('/kills');hide()
})
test('detail discards late response bodies after detach',async()=>{
 const root=await mount('detail','battle-detail');let complete:(value:string)=>void=()=>{};const body=new Promise<string>(resolve=>complete=resolve);fetchMock.mockResolvedValue({ok:true,status:200,headers:new Headers(),text:()=>body} as Response);q<HTMLAnchorElement>(root,'[data-battle-tab-link="timeline"]').click();await settle();root.remove();await settle();complete(fragment('Late content'));await settle();expect(root.textContent).not.toContain('Late content');expect(root.hasAttribute('aria-busy')).toBe(false)
})
async function generator(){history.replaceState(null,'','/battlegenerator');return mount('generator','battle-generator',root=>{mutateData(root,'#battle-generator-state',raw=>{raw.prefill={systems:[{id:30000142,name:'Jita'},{id:30002813,name:'Tama'}],startTime:'2026-09-24T12:00',endTime:'2026-09-24T13:00',battleId:0,autoAdvance:false}});q<HTMLInputElement>(root,'[name="generator_start"]').value='2026-09-24T12:00';q<HTMLInputElement>(root,'[name="generator_end"]').value='2026-09-24T13:00'})}
async function assign(root:HTMLElement){q<HTMLButtonElement>(root,'[data-generator-load]').click();await settle();q<HTMLButtonElement>(root,'[data-generator-lane="u"] [data-generator-entity-key="alliance-70121"] [data-generator-move="a"]').click();q<HTMLButtonElement>(root,'[data-generator-lane="u"] [data-generator-entity-key="alliance-70122"] [data-generator-move="b"]').click()}
test('generator rejects invalid picks, caps five systems, deduplicates and preserves UTC inputs',async()=>{
 const root=await generator(),picker=q(root,'[data-search-picker]');const pick=(detail:unknown)=>picker.dispatchEvent(new CustomEvent('search-pick',{bubbles:true,detail}));pick({id:7,name:'Wrong',type:'region'});for(let id=1;id<=7;id++)pick({id,name:'System '+id,type:'system'});pick({id:1,name:'Duplicate',type:'system'});expect(q(root,'[data-generator-systems]').children).toHaveLength(5);expect(q(root,'[data-generator-system-count]').textContent).toBe('5/5');const pending=pendingReads();q<HTMLButtonElement>(root,'[data-generator-load]').click();expect(JSON.parse(String(pending[0].options.body))).toMatchObject({startTime:'2026-09-24T12:00:00.000Z',endTime:'2026-09-24T13:00:00.000Z'});hide()
})
test('generator assignments retain nodes across side moves and image fallbacks remain keyboard usable',async()=>{
 const root=await generator();await assign(root);const red=q<HTMLElement>(root,'[data-generator-lane="a"] [data-generator-entity-key]'),image=q<HTMLImageElement>(red,'[data-generator-entity-image]');image.dispatchEvent(new Event('error'));const fallback=q<HTMLElement>(red,'[role="button"]');expect(fallback.tagName).toBe('SPAN');fallback.dispatchEvent(new KeyboardEvent('keydown',{bubbles:true,cancelable:true,key:'Enter'}));expect(q(root,'[data-generator-lane="u"] [data-generator-entity-key="alliance-70121"]')).toBeTruthy();expect(q(root,'[data-generator-lane="a"]').children).toHaveLength(0);q<HTMLButtonElement>(root,'[data-generator-lane="u"] [data-generator-entity-key="alliance-70121"] [data-generator-move="b"]').click();expect(q(root,'[data-generator-lane="b"] [data-generator-entity-key="alliance-70121"]')).toBe(red)
})
test('generator preview keeps backend validation errors and cancels stale preview reads',async()=>{
 const root=await generator();await assign(root);const pending=pendingReads();q<HTMLButtonElement>(root,'[data-generator-preview]').click();pending[0].complete(Response.json({error:'Selected entities assign a corporation to both sides'},{status:400}));await settle();expect(q(root,'[data-generator-preview-error]').textContent).toContain('corporation to both sides');q<HTMLButtonElement>(root,'[data-generator-preview]').click();input(root,'[data-generator-side-name="a"]','Newer side');expect(pending[1].signal.aborted).toBe(true);pending[1].complete(new Response(markup.preview));await settle();expect(q(root,'[data-generator-stage="3"]').hidden).toBe(true);expect(root.hasAttribute('aria-busy')).toBe(false)
})
test('generator saves the full preview but keeps newer edits and reuses the returned ID for an update',async()=>{
 const root=await generator();await assign(root);q<HTMLButtonElement>(root,'[data-generator-preview]').click();await settle();expect(q(root,'[data-generator-stage="3"]').hidden).toBe(false);const pending=pendingReads();q<HTMLButtonElement>(root,'[data-generator-save]').click();q<HTMLButtonElement>(root,'[data-generator-save]').click();expect(pending).toHaveLength(1);expect(JSON.parse(String(pending[0].options.body))).toMatchObject({kill_count:3,teams:[{name:'Fixture Red'},{name:'Fixture Blue'}]});input(root,'[data-generator-side-name="a"]','Newer red');pending[0].complete(Response.json({battle_id:1234}));await settle();expect(q<HTMLInputElement>(root,'[data-generator-side-name="a"]').value).toBe('Newer red');expect(q(root,'[data-generator-save-message]').textContent).toContain('newer unsaved changes');q<HTMLButtonElement>(root,'[data-generator-preview]').click();pending[1].complete(new Response(markup.preview));await settle();q<HTMLButtonElement>(root,'[data-generator-save]').click();expect(JSON.parse(String(pending[2].options.body)).battle_id).toBe(1234);pending[2].complete(Response.json({error:'Retry safely'},{status:503}));await settle();expect(q(root,'[data-generator-save-error]').textContent).toContain('Retry safely')
})
test('generator interrupted saves are never repeated automatically on page return',async()=>{
 const root=await generator();await assign(root);q<HTMLButtonElement>(root,'[data-generator-preview]').click();await settle();const pending=pendingReads();q<HTMLButtonElement>(root,'[data-generator-save]').click();hide();expect(pending[0].signal.aborted).toBe(true);show();expect(pending[1].path).toBe('/auth/me');pending[1].complete(Response.json({user:{characterId:4242}}));pending[0].complete(Response.json({battle_id:1234}));await settle();expect(q<HTMLButtonElement>(root,'[data-generator-save]').disabled).toBe(true);expect(q(root,'[data-generator-save-error]').textContent).toContain('interrupted');expect(pending.filter(read=>read.path.endsWith('/save'))).toHaveLength(1)
})
test('generator invalid save response disables repeat submission',async()=>{
 const root=await generator();await assign(root);q<HTMLButtonElement>(root,'[data-generator-preview]').click();await settle();fetchMock.mockResolvedValue(Response.json({battle_id:0}));q<HTMLButtonElement>(root,'[data-generator-save]').click();await settle();expect(q<HTMLButtonElement>(root,'[data-generator-save]').disabled).toBe(true);expect(q(root,'[data-generator-save-error]').textContent).toContain('Check your battles')
})

test('battle directory filters supersede requests, retain results on failure, retry and synchronize Back',async()=>{
 history.replaceState(null,'','/battles?page=3');const root=await mount('list','battles'),pending=pendingReads();q<HTMLButtonElement>(root,'[data-battles-hours="24"]').click();q<HTMLButtonElement>(root,'[data-battles-kills="25"]').click();expect(pending[0].signal.aborted).toBe(true);expect(location.search).not.toContain('page=');pending[1].complete(new Response(results('New matches')));await settle();pending[0].complete(new Response(results('Stale matches')));await settle();expect(q(root,'[data-battles-results]').textContent).toBe('New matches');q<HTMLButtonElement>(root,'[data-battles-custom]').click();pending[2].complete(new Response('Failure',{status:503}));await settle();expect(q(root,'[data-battles-results]').textContent).toBe('New matches');expect(q(root,'[data-battles-error]').hidden).toBe(false);q<HTMLButtonElement>(root,'[data-battles-retry]').click();pending[3].complete(new Response(results('Retry matches')));await settle();history.replaceState(null,'','/battles?hours=168');window.dispatchEvent(new PopStateEvent('popstate'));expect(q(root,'[data-battles-hours="168"]').getAttribute('aria-pressed')).toBe('true');hide();expect(pending[4].signal.aborted).toBe(true);expect(root.hasAttribute('aria-busy')).toBe(false)
})
test('battle directory search debounces, rejects obsolete responses and renders labels as text',async()=>{
 history.replaceState(null,'','/battles');const root=await mount('list','battles'),pending=pendingReads();vi.useFakeTimers();input(root,'[data-battles-search]','Older');await vi.advanceTimersByTimeAsync(301);input(root,'[data-battles-search]','Newer');await vi.advanceTimersByTimeAsync(301);expect(pending[0].signal.aborted).toBe(true);pending[1].complete(Response.json({hits:[{type:'alliance',id:'alliance_10',name:'<img src=x>',ticker:'NEW'},{type:'character',id:'character_11',name:'Excluded'}]}));await vi.advanceTimersByTimeAsync(0);pending[0].complete(Response.json({hits:[]}));await vi.advanceTimersByTimeAsync(0);const menu=q(root,'[data-battles-search-results]');expect(menu.children).toHaveLength(1);expect(menu.textContent).toContain('<img src=x>');q<HTMLButtonElement>(menu,'button').click();expect(location.search).toContain('eType=alliance&eId=10');expect(q(root,'[data-battles-search-loading]').hidden).toBe(true);hide()
})
async function map(){history.replaceState(null,'','/battles?view=map');const pending=pendingReads(),root=await mount('map','battles');return {root,pending}}
const geo=()=>Response.json({systems:[{solar_system_id:1}],regions:[{region_id:10,name:'Region'}]})
test('battle map geography becomes usable before markers; marker errors leave it usable',async()=>{
 const {root,pending}=await map();const geography=pending.find(read=>read.path.includes('/map/scope'))!,markers=pending.find(read=>read.path.includes('/conflicts/'))!;geography.complete(geo());await settle();await settle();expect(maps.create).toHaveBeenCalledTimes(1);expect(q(root,'[data-battles-map-surface]').getAttribute('aria-busy')).toBe('false');markers.complete(new Response('Failed',{status:503}));await settle();expect(q(root,'[data-battles-markers-error]').hidden).toBe(false);expect(q(root,'[data-battles-geography-error]').hidden).toBe(true);expect(maps.create.mock.results[0].value.destroy).not.toHaveBeenCalled()
})
test('battle map retains the renderer on fragment failure, applies late markers and destroys it on successful replacement',async()=>{
 const {root,pending}=await map();pending.find(read=>read.path.includes('/map/scope'))!.complete(geo());await settle();await settle();const renderer=maps.create.mock.results[0].value;pending.find(read=>read.path.includes('/conflicts/'))!.complete(Response.json({systems:[{solar_system_id:1,battle_count:2}]}));await settle();expect(renderer.setBattleSystems).toHaveBeenCalledWith([{solar_system_id:1,battle_count:2}]);q<HTMLButtonElement>(root,'[data-battles-hours="24"]').click();pending.at(-1)!.complete(new Response('Failed',{status:503}));await settle();expect(renderer.destroy).not.toHaveBeenCalled();q<HTMLButtonElement>(root,'[data-battles-view="list"]').click();pending.at(-1)!.complete(new Response(results('List')));await settle();expect(renderer.destroy).toHaveBeenCalledTimes(1);const options=maps.create.mock.calls[0][1] as GoMapOptions;options.onBattleSystem?.({solar_system_id:2} as Parameters<NonNullable<GoMapOptions['onBattleSystem']>>[0]);expect(location.search).not.toContain('eType=')
})
test('battle map scope reads supersede old data and cache valid geography; pagehide disposes everything',async()=>{
 const {root,pending}=await map();pending.find(read=>read.path.includes('/map/scope'))!.complete(geo());await settle();await settle();input(root,'[data-battles-map-scope]','wormhole','change');const wormhole=pending.find(read=>read.path.includes('type=wormhole'))!;expect(pending[0].signal.aborted).toBe(true);wormhole.complete(Response.json({wrong:'shape'}));await settle();expect(q(root,'[data-battles-geography-error]').hidden).toBe(false);input(root,'[data-battles-map-scope]','new-eden','change');await settle();await settle();expect(pending.filter(read=>read.path.includes('type=new-eden'))).toHaveLength(1);expect(maps.create).toHaveBeenCalledTimes(2);hide();expect(pending.at(-1)?.signal.aborted).toBe(true);expect(maps.create.mock.results[1].value.destroy).toHaveBeenCalledTimes(1);expect(root.hasAttribute('aria-busy')).toBe(false)
})

test('replay visibility suspends frames and resumes without jumping across hidden time',async()=>{
 const root=await mount('replay','battle-replay',replayData),slider=q<HTMLInputElement>(root,'[data-replay-time]');q<HTMLButtonElement>(root,'[data-replay-play]').click();frame(performance.now()+100);const time=Number(slider.value);vi.spyOn(document,'hidden','get').mockReturnValue(true);document.dispatchEvent(new Event('visibilitychange'));expect(frames.size).toBe(0);vi.spyOn(document,'hidden','get').mockReturnValue(false);document.dispatchEvent(new Event('visibilitychange'));frame(performance.now()+100);expect(Number(slider.value)-time).toBeLessThanOrEqual(15000);hide();expect(frames.size).toBe(0)
})
test('generator session expiry during preview shows login and retains selected sides',async()=>{
 const root=await generator();await assign(root);input(root,'[data-generator-side-name="a"]','Keep my side');fetchMock.mockResolvedValue(Response.json({error:'Expired'},{status:401}));q<HTMLButtonElement>(root,'[data-generator-preview]').click();await settle();expect(q(root,'[data-generator-login]').hidden).toBe(false);expect(q(root,'[data-generator-editor]').hidden).toBe(true);expect(q<HTMLInputElement>(root,'[data-generator-side-name="a"]').value).toBe('Keep my side');expect(q(root,'[data-generator-lane="a"]').children).toHaveLength(1)
})
test('generator does not apply an error body completed after the page is detached',async()=>{
 const root=await generator();await assign(root);let complete:(value:unknown)=>void=()=>{};const body=new Promise<unknown>(resolve=>complete=resolve),response=Response.json({},{status:400});vi.spyOn(response,'json').mockImplementation(()=>body);fetchMock.mockResolvedValue(response);q<HTMLButtonElement>(root,'[data-generator-preview]').click();await settle();root.remove();await settle();complete({error:'Late error'});await settle();expect(q(root,'[data-generator-preview-error]').textContent).not.toContain('Late error');expect(root.hasAttribute('aria-busy')).toBe(false)
})

test('detail retains the cursor for returning to the initial later page',async()=>{
 history.replaceState(null,'','/battle/1172169/kills?page=2&limit=100&after=100');const root=await mount('kills','battle-detail',root=>{const list=q<HTMLElement>(root,'#kill-list');list.dataset.page='2';list.dataset.limit='100';list.dataset.nextCursor='200';const button=document.createElement('button');button.dataset.killPage='3';q(root,'[data-battle-killfeed]').append(button)}),pending=pendingReads();q<HTMLButtonElement>(root,'[data-kill-page="3"]').click();expect(pending[0].path).toContain('after=200');pending[0].complete(new Response(kills(300,'300').replace('data-kill-page="3"','data-kill-page="2"')));await vi.waitFor(()=>expect(root.querySelector('[data-fixture-row="300"]')).not.toBeNull());q<HTMLButtonElement>(root,'[data-kill-page="2"]').click();expect(pending[1].path).toContain('page=2&limit=100&after=100');hide()
})

test('battle map scope switches reuse matching markers after a successful response',async()=>{
 const {root,pending}=await map()
 pending.find(read=>read.path.includes('/map/scope'))!.complete(geo())
 pending.find(read=>read.path.includes('/conflicts/'))!.complete(Response.json({systems:[{solar_system_id:1,battle_count:7}]}))
 await settle();await settle()
 input(root,'[data-battles-map-scope]','wormhole','change')
 pending.find(read=>read.path.includes('type=wormhole'))!.complete(geo())
 await settle();await settle()
 expect(pending.filter(read=>read.path.includes('/conflicts/'))).toHaveLength(1)
 expect(q(root,'[data-battles-map-status]').textContent).toContain('7 matching battles')
})

test('replay fragments request the compact format without adding it to the public URL',async()=>{
 const root=await mount('detail','battle-detail'),pending=pendingReads()
 q<HTMLAnchorElement>(root,'[data-battle-tab-link="replay"]').click()
 const url=new URL(pending[0].path,location.origin)
 expect(url.pathname).toBe('/_fragments/battle/1172169/replay')
 expect(url.searchParams.get('wire')).toBe('2')
 expect(location.search).not.toContain('wire')
 pending[0].complete(new Response(fragment('Replay')))
 await settle()
 expect(q(root,'[data-battle-content]').textContent).toContain('Replay')
})

test('composition initializes server counts without reading the full dataset',async()=>{
 const root=await mount('composition','battle-composition',section=>{
  for(const panel of section.querySelectorAll<HTMLElement>('[data-battle-composition-team]'))panel.dataset.battleInitialPilotCount='1200'
  q(section,'#battle-composition-data').textContent='intentionally unread at connection'
 })
 expect(q(root,'[data-battle-composition-more]').hidden).toBe(false)
 expect(q(root,'[data-battle-composition-more]').textContent).toBe('Show more (700 remaining)')
})

async function externalComposition(endpoint='/api/battle/42/composition'){
 let payload:Record<string,unknown>={}
 const pending=pendingReads()
 const root=await mount('composition','battle-composition',section=>{
  const script=q(section,'#battle-composition-data')
  payload=JSON.parse(script.textContent!)
  script.remove()
  section.dataset.battleCompositionUrl=endpoint
  section.dataset.action+=' pagehide@window->battle-composition#hide pageshow@window->battle-composition#show'
  for(const panel of section.querySelectorAll<HTMLElement>('[data-battle-composition-team]'))panel.dataset.battleInitialPilotCount='1200'
  section.insertAdjacentHTML('beforeend','<div hidden data-battle-composition-feedback><span role="status" data-battle-composition-status></span><button hidden data-battle-composition-retry>Retry</button></div>')
 })
 return {root,payload,pending}
}

test('large composition keeps SSR rows and folds pending controls into one same-origin read',async()=>{
 const {root,pending,payload}=await externalComposition()
 const initial=q(root,'[data-battle-composition-individuals] img')
 expect(pending).toHaveLength(0)
 input(root,'[data-battle-composition-search]','No such pilot')
 q<HTMLButtonElement>(root,'[data-battle-composition-view="by_ship"]').click()
 expect(pending).toHaveLength(1)
 expect(pending[0]).toMatchObject({path:'/api/battle/42/composition',options:{mode:'same-origin',credentials:'same-origin',redirect:'error'}})
 expect(q(root,'[data-battle-composition-status]').textContent).toContain('Loading')
 expect(q(root,'[data-battle-composition-individuals] img')).toBe(initial)
 pending[0].complete(Response.json(payload))
 await vi.waitFor(()=>expect(q(root,'[data-battle-composition-count]').textContent).toBe('0 ship types'))
 q<HTMLButtonElement>(root,'[data-battle-composition-reset]').click()
 expect(q(root,'[data-battle-aggregate-table]').hidden).toBe(false)
 expect(q(root,'[data-battle-composition-aggregates]').childElementCount).toBeGreaterThan(0)
 expect(pending).toHaveLength(1)
})

test('failed external composition leaves existing rows and retries the current filter',async()=>{
 const {root,pending,payload}=await externalComposition()
 input(root,'[data-battle-composition-search]','No such pilot')
 const image=q(root,'[data-battle-composition-individuals] img')
 pending[0].complete(new Response('Failed',{status:503}))
 const retry=q<HTMLButtonElement>(root,'[data-battle-composition-retry]')
 await vi.waitFor(()=>expect(retry.hidden).toBe(false))
 expect(q(root,'[role="status"]').textContent).toContain('Could not load')
 expect(q(root,'[data-battle-composition-individuals] img')).toBe(image)
 retry.click();pending[1].complete(Response.json({teams:[]}))
 await vi.waitFor(()=>expect(retry.hidden).toBe(false))
 retry.click();pending[2].complete(Response.json(payload))
 await vi.waitFor(()=>expect(q(root,'[data-battle-composition-count]').textContent).toBe('0 pilots'))
 expect(q<HTMLInputElement>(root,'[data-battle-composition-search]').value).toBe('No such pilot')
})

test('composition aborts on page hide, resumes the last intent, and ignores detached responses',async()=>{
 const {root,pending,payload}=await externalComposition()
 input(root,'[data-battle-composition-search]','No such pilot')
 hide();expect(pending[0].signal.aborted).toBe(true)
 show();expect(pending).toHaveLength(2)
 pending[0].complete(Response.json(payload));await settle()
 const status=q(root,'[data-battle-composition-status]');expect(status.textContent).toContain('Loading')
 const counter=q(root,'[data-battle-composition-count]'),original=counter.textContent
 root.remove();await settle();expect(pending[1].signal.aborted).toBe(true)
 pending[1].complete(Response.json(payload));await settle();expect(counter.textContent).toBe(original)
})

test('composition refuses an external renderer URL before issuing a request',async()=>{
 const {root,pending}=await externalComposition('https://elsewhere.invalid/api/battle/42/composition')
 input(root,'[data-battle-composition-search]','a')
 await vi.waitFor(()=>expect(q(root,'[data-battle-composition-retry]').hidden).toBe(false))
 expect(pending).toHaveLength(0)
})
