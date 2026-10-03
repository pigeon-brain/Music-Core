import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import FilterPresets from '../src/FilterPresets';
import {createCoreApi} from '../src/api/client';
import {condition,type Rule} from '../src/types';
import type {FilterPreset} from '../src/filterPresetModel';
import '../src/style.css';

const rows=new Map<string,FilterPreset>(Array.from({length:52},(_,i)=>[String(i),{id:String(i),name:`필터 ${String(i).padStart(2,'0')}`,version:1,rule:{kind:'condition',field:'rating',op:'gte',value:4}}]));
const receipts=new Map<string,unknown>();let lose=false,saves=0;
const api=createCoreApi({transport:async(raw,init)=>{
  const url=new URL(String(raw),'http://fixture.test'),id=url.pathname.split('/')[3],body=init?.body?JSON.parse(String(init.body)):null;
  const reply=(data:unknown,status=200)=>new Response(JSON.stringify(data),{status,headers:{'Content-Type':'application/json'}});
  if(init?.method==='GET'){
    if(id){await new Promise(r=>setTimeout(r,50));return rows.has(id)?reply(rows.get(id)):reply({detail:'삭제된 필터'},404);}
    const all=[...rows.values()].filter(p=>p.name.includes(url.searchParams.get('q')||'')),offset=Number(url.searchParams.get('offset')||0);
    return reply({total:all.length,offset,items:all.slice(offset,offset+50).map(({id,name,version})=>({id,name,version}))});
  }
  if(receipts.has(body.operation_id))return reply(receipts.get(body.operation_id));
  const previous=rows.get(id);if((previous?.version||0)!==body.expected_version)return reply({detail:'필터가 변경됐습니다. 새로 불러오세요.'},409);
  const result=init?.method==='DELETE'?{id,deleted:true,version:body.expected_version}:{id,name:body.name,version:body.expected_version+1,rule:body.rule};
  if(init?.method==='DELETE')rows.delete(id);else rows.set(id,result as FilterPreset);
  receipts.set(body.operation_id,result);saves++;
  if(lose){lose=false;throw new Error('응답 유실 예제');}return reply(result);
}});
function Fixture(){const [rule,setRule]=useState<Rule>(condition()),[stats,setStats]=useState('');return <main style={{width:700,maxWidth:'100%',margin:'auto',padding:12}}>
  <h1>저장 필터 검사</h1><p>PC 예제 · 운영 데이터 변경 없음</p>
  <button onClick={()=>{lose=true;}}>다음 저장 응답 유실</button><button onClick={()=>{const row=rows.get('0')!;rows.set('0',{...row,version:row.version+1,name:'다른 기기 수정'});}}>다른 기기에서 수정</button>
  <button onClick={()=>setStats(`저장 효과 ${saves}회 / 필터 ${rows.size}개`)}>서버 상태 확인</button><output>{stats}</output>
  <FilterPresets api={api} userId="fixture" rule={rule} onChange={setRule}/><output aria-label="현재 조건">{JSON.stringify(rule)}</output>
</main>;}
const root=createRoot(document.getElementById('root')!);root.render(<Fixture/>);if(import.meta.hot)import.meta.hot.dispose(()=>root.unmount());
