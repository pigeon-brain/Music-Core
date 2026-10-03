"use strict";
for(const button of document.querySelectorAll("[data-zoom]")) button.addEventListener("click",()=>{
 const dialog=document.getElementById("image-dialog"),image=document.getElementById("expanded-image");
 image.src=button.dataset.zoom;image.alt=button.dataset.title;
 document.getElementById("image-title").textContent=button.dataset.title;dialog.showModal();
});
for(const button of document.querySelectorAll("[data-close]")) button.addEventListener("click",()=>button.closest("dialog").close());
for(const dialog of document.querySelectorAll("dialog")) dialog.addEventListener("click",event=>{if(event.target===dialog){const r=dialog.getBoundingClientRect();if(event.clientX<r.left||event.clientX>r.right||event.clientY<r.top||event.clientY>r.bottom)dialog.close();}});
const menu=document.querySelector(".docs-menu");
if(menu)menu.addEventListener("click",()=>{const expanded=menu.getAttribute("aria-expanded")!=="true";menu.setAttribute("aria-expanded",String(expanded));document.getElementById("docs-sidebar").classList.toggle("open",expanded);});
const searchDialog=document.getElementById("search-dialog");
if(searchDialog){
 const field=document.getElementById("doc-search"),results=document.getElementById("search-results"),count=document.getElementById("search-count");let index=null,loading=null;
 const normalize=text=>text.toLocaleLowerCase().replace(/\s+/g," ").trim();
 function render(){if(!index)return;const query=normalize(field.value),words=query.split(" ").filter(Boolean);results.replaceChildren();if(!words.length){count.textContent="설정 이름이나 증상을 입력하세요.";return;}const found=index.filter(item=>words.every(word=>normalize(item.title+" "+item.text).includes(word)));count.textContent=found.length?found.length+"개 항목":"일치하는 문서가 없습니다. 다른 검색어를 입력하세요.";for(const item of found.slice(0,30)){const a=document.createElement("a"),title=document.createElement("strong"),snippet=document.createElement("small");a.className="search-result";a.href=item.url;title.textContent=item.title;snippet.textContent=item.text.replace(/\s+/g," ").trim().slice(0,115)+"…";a.append(title,snippet);a.addEventListener("click",()=>searchDialog.close());results.append(a);}}
 async function openSearch(){searchDialog.showModal();field.focus();if(!index){count.textContent="검색 문서를 불러오는 중…";try{loading ||= fetch("search-index.json").then(r=>{if(!r.ok)throw Error("index");return r.json();});index=await loading;}catch{loading=null;count.textContent="검색을 불러오지 못했습니다. 문서 목록에서 이동하거나 다시 열어 주세요.";return;}}render();}
 document.querySelector("[data-search-open]").addEventListener("click",openSearch);field.addEventListener("input",render);
 document.addEventListener("keydown",event=>{if((event.ctrlKey||event.metaKey)&&event.key.toLowerCase()==="k"){event.preventDefault();if(!searchDialog.open)openSearch();}});
}
const siteMenuButton=document.querySelector('.site-menu-toggle');
if(siteMenuButton){
 const siteNav=document.getElementById('site-navigation');
 const closeSiteMenu=()=>{siteMenuButton.setAttribute('aria-expanded','false');siteMenuButton.setAttribute('aria-label','메뉴 열기');siteNav.classList.remove('open');};
 siteMenuButton.addEventListener('click',()=>{const open=siteMenuButton.getAttribute('aria-expanded')!=='true';siteMenuButton.setAttribute('aria-expanded',String(open));siteMenuButton.setAttribute('aria-label',open?'메뉴 닫기':'메뉴 열기');siteNav.classList.toggle('open',open);});
 document.addEventListener('keydown',event=>{if(event.key==='Escape')closeSiteMenu();});
 document.addEventListener('click',event=>{if(!event.target.closest('.site-header'))closeSiteMenu();});
}

// Product examples are explanatory diagrams; screenshots remain actual app captures.
const reduceMotion=window.matchMedia('(prefers-reduced-motion: reduce)');
const screenGallery=document.querySelector('[data-screen-gallery]');
if(screenGallery){
 const screens={albums:{title:'앨범 목록',caption:'Windows · 앨범 라이브러리',height:1058},player:{title:'지금 재생',caption:'Windows · 지금 재생',height:1027}};
 for(const control of screenGallery.querySelectorAll('[data-screen]'))control.addEventListener('click',()=>{
  const key=control.dataset.screen,screen=screens[key],capture=screenGallery.querySelector('.app-capture'),button=capture.querySelector('[data-zoom]'),img=button.querySelector('img');
  if(control.getAttribute('aria-pressed')==='true')return;
  for(const other of screenGallery.querySelectorAll('[data-screen]'))other.setAttribute('aria-pressed',String(other===control));
  button.dataset.zoom=`assets/${key}.png`;button.dataset.title=`Music Core · ${screen.title}`;button.setAttribute('aria-label',`${screen.title} 실제 화면 확대`);
  img.onload=()=>{if(!reduceMotion.matches)img.animate([{opacity:.5},{opacity:1}],{duration:200,easing:'ease-out'});};
  img.src=`assets/${key}.png`;img.alt=`Music Core Windows 앱의 실제 ${screen.title} 화면`;img.height=screen.height;capture.querySelector('figcaption span').textContent=screen.caption;
 });
}
const featureSearch=document.getElementById('feature-search');
if(featureSearch){
 const rows=[...document.querySelectorAll('.feature-entry')],buttons=[...document.querySelectorAll('[data-category]')],count=document.getElementById('feature-count'),empty=document.querySelector('.feature-empty');
 let category='all';
 const normalize=value=>value.normalize('NFKC').toLocaleLowerCase().replace(/\s+/g,' ').trim();
 const searchable=new Map(rows.map(row=>[row,normalize(row.textContent)]));
 function filterFeatures(updateUrl=true){
  const terms=normalize(featureSearch.value).split(' ').filter(Boolean);let visible=0;
  for(const row of rows){const matches=(category==='all'||row.dataset.featureCategory===category)&&terms.every(term=>searchable.get(row).includes(term));row.hidden=!matches;if(matches)visible++;}
  for(const button of buttons)button.setAttribute('aria-pressed',String(button.dataset.category===category));
  count.textContent=`${visible}개 기능`;empty.hidden=visible!==0;
  if(updateUrl){const url=new URL(location.href);if(category==='all')url.searchParams.delete('category');else url.searchParams.set('category',category);if(featureSearch.value.trim())url.searchParams.set('q',featureSearch.value.trim());else url.searchParams.delete('q');history.replaceState(null,'',url);}
 }
 function restoreFilters(){const params=new URLSearchParams(location.search),requested=params.get('category');category=buttons.some(button=>button.dataset.category===requested)?requested:'all';featureSearch.value=params.get('q')||'';filterFeatures(false);}
 for(const button of buttons)button.addEventListener('click',()=>{category=button.dataset.category;filterFeatures();});
 featureSearch.addEventListener('input',()=>filterFeatures());
 document.getElementById('clear-feature-filters').addEventListener('click',()=>{category='all';featureSearch.value='';filterFeatures();featureSearch.focus();});
 window.addEventListener('popstate',restoreFilters);restoreFilters();
}
// One short entrance per section; no scroll scrubbing, loops or hidden content.
if(!reduceMotion.matches&&'IntersectionObserver' in window){
 const entrance=new IntersectionObserver(entries=>{for(const entry of entries){if(!entry.isIntersecting)continue;entry.target.animate([{opacity:.45,transform:'translateY(10px)'},{opacity:1,transform:'translateY(0)'}],{duration:420,easing:'cubic-bezier(.2,.65,.3,1)'});entrance.unobserve(entry.target);}},{threshold:.15});
 for(const element of document.querySelectorAll('.marketing .section-intro,.marketing .smart-copy,.marketing .migration-inner>div:first-child,.marketing .environment-list'))entrance.observe(element);
}

// Pointer depth is limited to the hero, event driven, and disabled for reduced motion/touch.
const depthObject=document.querySelector('[data-depth]');
if(depthObject && matchMedia('(hover: hover) and (pointer: fine)').matches){
 let depthFrame=0;
 depthObject.addEventListener('pointermove',event=>{
  if(reduceMotion.matches || depthFrame)return;
  const x=event.clientX,y=event.clientY;
  depthFrame=requestAnimationFrame(()=>{const r=depthObject.getBoundingClientRect();depthObject.style.setProperty('--rx',`${-(y-r.top-r.height/2)/r.height*4}deg`);depthObject.style.setProperty('--ry',`${(x-r.left-r.width/2)/r.width*5}deg`);depthFrame=0;});
 });
 depthObject.addEventListener('pointerleave',()=>{cancelAnimationFrame(depthFrame);depthFrame=0;depthObject.style.setProperty('--rx','0deg');depthObject.style.setProperty('--ry','0deg');});
 reduceMotion.addEventListener('change',()=>{depthObject.style.setProperty('--rx','0deg');depthObject.style.setProperty('--ry','0deg');});
}

for(const control of document.querySelectorAll('[data-feature-screen]'))control.addEventListener('click',()=>{
 for(const button of document.querySelectorAll('[data-feature-screen]'))button.setAttribute('aria-pressed',String(button===control));
 for(const panel of document.querySelectorAll('[data-feature-panel]'))panel.hidden=panel.dataset.featurePanel!==control.dataset.featureScreen;
});
