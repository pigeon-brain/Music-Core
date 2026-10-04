import React from 'react';import {createRoot} from 'react-dom/client';import Connections from '../src/Connections';import '../src/style.css';
declare global {interface Window {sourceCalls:any[];}}
window.sourceCalls=[];window.MusicCoreHost={request:async(action,body)=>{window.sourceCalls.push({action,body});if(action==='list')return {items:[],activeId:null,localSupported:true,fileSupported:true} as any;if(action==='save')return {id:'saved'} as any;if(action==='select')return {} as any;throw Error(action);}};
createRoot(document.getElementById('root')!).render(<Connections initial/>);
