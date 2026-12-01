import {Controller} from '@hotwired/stimulus';
import {registerController} from './controllers/application';
import {iconHref} from './icon-hrefs';
import {isRecord} from './shared/json';
import {requiredElement,eventElement} from './shared/dom';
import {readComposition,isCompositionView,isCompositionSortKey,type CompositionTeam,type CompositionView,type CompositionPilot,type CompositionAggregate,type CompositionRow,type CompositionFilters,type CompositionSort,type CompositionSortKey} from './shared/battle-model';
const numberValue=(value:unknown)=>typeof value==='number'&&Number.isFinite(value)?value:0;
const pilot=(row:CompositionRow):row is CompositionPilot=>'character_id'in row;
const textValue=(row:CompositionRow,key:CompositionSortKey)=>key==='name'?(!pilot(row)?row.name:''):key==='ship_name'?(pilot(row)?row.ship_name:''):key==='character_name'?(pilot(row)?row.character_name:''):'';
const numericValue=(row:CompositionRow,key:CompositionSortKey)=>key==='count'||key==='losses'?(!pilot(row)?row[key]:0):key==='isk_lost'||key==='damage_done'||key==='damage_taken'?numberValue(row[key]):0;
export function selectBattleCompositionRows(team:CompositionTeam|undefined,view:'individuals',filters:CompositionFilters,sort:CompositionSort):CompositionPilot[];
export function selectBattleCompositionRows(team:CompositionTeam|undefined,view:'by_ship'|'by_group',filters:CompositionFilters,sort:CompositionSort):CompositionAggregate[];
export function selectBattleCompositionRows(team:CompositionTeam|undefined,view:CompositionView,filters:CompositionFilters,sort:CompositionSort):CompositionRow[];
export function selectBattleCompositionRows(team:CompositionTeam|undefined,view:CompositionView,filters:CompositionFilters,sort:CompositionSort):CompositionRow[]{
 const needle=filters.search.toLowerCase();
 const matches=(name:string)=>!needle||name.toLowerCase().includes(needle);
 const source:CompositionRow[]=view==='individuals'?team?.individuals??[]:view==='by_ship'?team?.by_ship??[]:team?.by_group??[];
 const rows=source.filter(row=>(!filters.group||row.ship_group_id===filters.group)&&(!filters.losses||(pilot(row)?row.deaths:row.losses)>0)&&(pilot(row)?matches(row.ship_name)||matches(row.character_name)||matches(row.corporation_name):matches(row.name)));
 if(sort.key==='default')return rows.sort((a,b)=>b.rank-a.rank||(pilot(a)&&pilot(b)?b.isk_lost-a.isk_lost||numberValue(b.damage_done)-numberValue(a.damage_done)||a.character_name.localeCompare(b.character_name):!pilot(a)&&!pilot(b)?b.count-a.count||b.isk_lost-a.isk_lost:0));
 return rows.sort((a,b)=>(sort.dir==='asc'?1:-1)*(['ship_name','character_name','name'].includes(sort.key)?textValue(a,sort.key).localeCompare(textValue(b,sort.key)):numericValue(a,sort.key)-numericValue(b,sort.key)));
}
function createComposition(section:HTMLElement) {
  const q=<T extends Element=HTMLElement>(selector:string)=>requiredElement<T>(section,selector);
  const field=<T extends Element=HTMLElement>(node:ParentNode,name:string)=>requiredElement<T>(node,`[data-battle-${name}]`);
  const get=<T extends Element=HTMLElement>(node:ParentNode,selector:string)=>requiredElement<T>(node,selector);
  const sourceURL=section.dataset.battleCompositionUrl;
  const inline=section.querySelector<HTMLScriptElement>('#battle-composition-data');
  let data:ReturnType<typeof readComposition>|undefined;
  const team=(i:number)=>data?.teams[i];
  const readInline=()=>data??=readComposition(JSON.parse(inline?.textContent??'null'));
  const panels=Array.from(section.querySelectorAll<HTMLElement>('[data-battle-composition-team]'));
  const search=q<HTMLInputElement>('[data-battle-composition-search]'),group=q<HTMLSelectElement>('[data-battle-composition-group]'),loss=q<HTMLInputElement>('[data-battle-composition-loss]');
  const filters={search:'',group:Number(group.value)||null,losses:false},limits=panels.map(()=>500);
  const sorts:Record<CompositionView,CompositionSort>={individuals:{key:'default',dir:'desc'},by_ship:{key:'default',dir:'desc'},by_group:{key:'default',dir:'desc'}};
  let view:CompositionView='individuals';
  const number=(value:number|undefined)=>Number(value??0).toLocaleString('en-US');
  const compact=(input:number)=>{const value=numberValue(input);return value>=1e12?(value/1e12).toFixed(2)+'t':value>=1e9?(value/1e9).toFixed(2)+'b':value>=1e6?(value/1e6).toFixed(2)+'m':value>=1e3?(value/1e3).toFixed(1)+'k':Number(value).toFixed(0);};
  const entity=(kind:string,id:number)=>`https://images.evetech.net/${kind}/${id}/logo?size=32`;
  const text=(node:HTMLElement,name:string,value:string)=>{field(node,name).textContent=value;};
  const image=(node:HTMLElement,name:string,src:string)=>{const img=field<HTMLImageElement>(node,name);img.hidden=!src;if(src)img.src=src;else img.removeAttribute('src');};
  const link=(node:HTMLElement,name:string,path:string|null,value:string)=>{const el=field<HTMLAnchorElement>(node,name);el.textContent=value;if(path)el.href=path;else el.removeAttribute('href');};
  const lost=(node:HTMLElement,name:string,value:number,format:(value:number)=>string)=>{const cell=field(node,name);cell.textContent=value>0?format(value):'—';cell.classList.toggle('text-red-400',value>0);cell.classList.toggle(view==='individuals'?'text-gray-700':'text-gray-600',value<=0);};
  const templates={individual:q<HTMLTemplateElement>('[data-battle-individual-template]'),aggregate:q<HTMLTemplateElement>('[data-battle-aggregate-template]')};
  const pilotRows=new Map<number,CompositionPilot[]>();
  const rowNode=(row:CompositionRow)=>{
    const pilots=pilot(row);
    const node=(pilots?templates.individual:templates.aggregate).content.firstElementChild?.cloneNode(true);
    if(!(node instanceof HTMLElement))throw new Error('Missing composition row template');
    const id=view==='by_group'?row.ship_group_id:row.ship_type_id;
    image(node,'ship-image',view==='by_group'||!id?'':`/images/types/${id}/render?size=32`);
    link(node,'ship-link',id?`/${view==='by_group'?'group':'item'}/${id}`:null,pilot(row)?row.ship_name||'?':row.name);
    if(pilot(row)){
      const ship=field(node,'ship-link');ship.classList.toggle('text-red-300',row.deaths>0);ship.classList.toggle('text-gray-300',!row.deaths);
      link(node,'group-link',row.ship_group_id?`/group/${row.ship_group_id}`:null,row.ship_group_name||'?');
      image(node,'pilot-image',row.alliance_id?entity('alliances',row.alliance_id):row.corporation_id?entity('corporations',row.corporation_id):'');
      link(node,'pilot-link',row.character_id?`/character/${row.character_id}`:null,row.character_name||'Unknown');text(node,'pilot-corp',row.corporation_name||'');
    }else{text(node,'count',number(row.count));lost(node,'losses',row.losses,number);}
    lost(node,'lost',row.isk_lost,compact);text(node,'damage',number(numberValue(row.damage_done)));text(node,'taken',number(numberValue(row.damage_taken)));return node;
  };
  const render=()=>{
    for(const button of section.querySelectorAll<HTMLElement>('[data-battle-composition-view]')){const active=button.dataset.battleCompositionView===view;button.setAttribute('aria-pressed',String(active));for(const cls of ['bg-blue-500/10','text-blue-400'])button.classList.toggle(cls,active);button.classList.toggle('text-gray-500',!active);}
    for(const button of section.querySelectorAll<HTMLElement>('[data-battle-composition-sort]')){
      const sort=sorts[button.dataset.battleSortView==='individuals'?'individuals':view==='by_group'?'by_group':'by_ship'];
      const use=get<SVGUseElement>(button,'use');use.setAttribute('href',iconHref(sort.key===button.dataset.battleCompositionSort?sort.dir==='asc'?'chevron-up':'chevron-down':'chevrons-up-down'));
      if(button.dataset.battleSortView==='aggregate'&&button.dataset.battleCompositionSort==='name')get<HTMLElement>(button,'span').textContent=view==='by_group'?'Ship Group':'Ship';
    }
    for(const panel of panels)renderTeam(panel,false);
  };
  function renderTeam(panel:HTMLElement,expand:boolean){
    const i=Number(panel.dataset.battleCompositionTeam),pilots=view==='individuals';
    const cached=expand?pilotRows.get(i):undefined;
    const rows=cached??selectBattleCompositionRows(team(i),view,filters,sorts[view]);
    get(panel,'[data-battle-composition-count]').textContent=`${number(rows.length)} ${pilots?'pilots':view==='by_group'?'ship groups':'ship types'}`;
    get(panel,'[data-battle-individual-table]').hidden=!pilots;
    get(panel,'[data-battle-aggregate-table]').hidden=pilots;
    const body=get(panel,pilots?'[data-battle-composition-individuals]':'[data-battle-composition-aggregates]');
    const end=pilots?Math.min(rows.length,limits[i]):rows.length;
    // The initial rows were sorted on the server. Confirm the prefix before
    // appending if a browser locale sorted a tied pilot differently.
    const retain=expand&&(cached!==undefined||Array.from(body.children).every((node,index)=>{
      const row=rows[index];
      return row&&pilot(row)&&node.querySelector('[data-battle-pilot-link]')?.getAttribute('href')===(row.character_id?`/character/${row.character_id}`:'#')&&
        node.querySelector('[data-battle-ship-link]')?.getAttribute('href')===(row.ship_type_id?`/item/${row.ship_type_id}`:'#');
    }));
    const added=document.createDocumentFragment();
    for(let n=retain?body.childElementCount:0;n<end;n++)added.append(rowNode(rows[n]));
    if(retain)body.append(added);else body.replaceChildren(added);
    if(view==='individuals')pilotRows.set(i,rows as CompositionPilot[]);
    const empty=get(panel,'[data-battle-composition-empty]');empty.hidden=rows.length>0;
    empty.textContent=pilots?'No pilots':view==='by_ship'?'No ships':'No ship groups';
    const more=get(panel,'[data-battle-composition-more]');more.hidden=!pilots||rows.length<=end;
    more.textContent=`Show more (${number(rows.length-end)} remaining)`;
  }
  let request:AbortController|undefined;
  let refreshAll=false,interrupted=false;
  const expansions=new Set<HTMLElement>();
  function feedback(state:'busy'|'failed'|'idle'){
    if(!sourceURL)return;
    const box=q('[data-battle-composition-feedback]'),retry=q<HTMLButtonElement>('[data-battle-composition-retry]');
    box.hidden=state==='idle';retry.hidden=state!=='failed';
    q('[data-battle-composition-status]').textContent=state==='busy'?'Loading full composition…':state==='failed'?'Could not load the full composition.':'';
    for(const panel of panels){if(state==='busy')panel.setAttribute('aria-busy','true');else panel.removeAttribute('aria-busy');}
  }
  function apply(){
    if(refreshAll)render();
    else for(const panel of expansions)renderTeam(panel,true);
    refreshAll=false;expansions.clear();
  }
  async function load(){
    if(request)return;
    const current=new AbortController();request=current;
    const active=()=>request===current&&section.isConnected;
    feedback('busy');
    try{
      const url=new URL(sourceURL!,location.href);
      if(url.origin!==location.origin||!['https:','http:'].includes(url.protocol))throw new Error('Invalid composition URL');
      const response=await fetch(url.pathname+url.search,{mode:'same-origin',credentials:'same-origin',redirect:'error',signal:current.signal,headers:{Accept:'application/json'}});
      if(!active())return;
      if(!response.ok)throw new Error('Composition request failed');
      const payload:unknown=await response.json();
      if(!active())return;
      if(!isRecord(payload)||!Array.isArray(payload.teams)||payload.teams.length!==panels.length||!payload.teams.every(isRecord))throw new Error('Invalid composition data');
      data=readComposition(payload);
      apply();feedback('idle');
    }catch{if(active())feedback('failed');}
    finally{if(request===current)request=undefined;}
  }
  function update(panel?:HTMLElement){
    if(panel)expansions.add(panel);else refreshAll=true;
    if(data){apply();return;}
    if(inline){readInline();apply();return;}
    if(sourceURL)void load();
  }
  function input(event:Event){if(event.target===search){filters.search=search.value;limits.fill(500);update();}}
  function change(event:Event){if(event.target===group)filters.group=Number(group.value)||null;else if(event.target===loss)filters.losses=loss.checked;else return;limits.fill(500);update();}
  function click(event:MouseEvent){
    const button=eventElement(event.target)?.closest<HTMLButtonElement>('button');if(!button)return;
    if(button.hasAttribute('data-battle-composition-retry')){search.focus({preventScroll:true});void load();return;}
    if(button.hasAttribute('data-battle-composition-view')){const value=button.dataset.battleCompositionView;if(!isCompositionView(value))return;view=value;}
    else if(button.hasAttribute('data-battle-composition-sort')){const target=button.dataset.battleSortView==='individuals'?'individuals':view;const current=sorts[target],key=button.dataset.battleCompositionSort;if(!isCompositionSortKey(key))return;sorts[target]={key,dir:current.key===key&&current.dir==='desc'?'asc':'desc'};}
    else if(button.hasAttribute('data-battle-composition-more')){const panel=button.closest<HTMLElement>('[data-battle-composition-team]');
      if(!panel||view!=='individuals')return;
      limits[Number(panel.dataset.battleCompositionTeam)]+=500;
      update(panel);return;}
    else if(button.hasAttribute('data-battle-composition-reset')){search.value='';group.value='';loss.checked=false;Object.assign(filters,{search:'',group:null,losses:false});limits.fill(500);}
    else return;update();
  }
  function hide(){
    interrupted||=Boolean(request);
    if(request){request.abort();request=undefined;feedback('idle');}
  }
  function resume(){if(interrupted){interrupted=false;void load();}}
  // The server already rendered the initial rows. Only initialize visibility
  // controls; leave those image nodes intact until the user changes a view.
  for(const panel of panels){
    let count=Number(panel.dataset.battleInitialPilotCount);
    if(!Number.isSafeInteger(count)||count<0){
      if(inline)readInline();
      const rows=team(Number(panel.dataset.battleCompositionTeam))?.individuals??[];
      count=filters.group?rows.reduce((n,row)=>n+Number(row.ship_group_id===filters.group),0):rows.length;
    }
    get(panel,'[data-battle-composition-empty]').hidden=count>0;
    const more=get(panel,'[data-battle-composition-more]');more.hidden=count<=500;
    more.textContent=`Show more (${number(Math.max(0,count-500))} remaining)`;
  }
  return {click,input,change,hide,resume};
}

export class BattleCompositionController extends Controller<HTMLElement>{
 private ui:ReturnType<typeof createComposition>|undefined
 connect(){if(this.ui)this.ui.resume();else this.ui=createComposition(this.element)}
 hide(){this.ui?.hide()}
 show(event:PageTransitionEvent){if(event.persisted)this.ui?.resume()}
 disconnect(){this.hide()}
 click(event:MouseEvent){this.ui?.click(event)}
 input(event:Event){this.ui?.input(event)}
 change(event:Event){this.ui?.change(event)}
}
registerController('battle-composition',BattleCompositionController)
