import {useLayoutEffect,useRef,useState} from 'react';
import {useLocation,useNavigationType} from 'react-router-dom';
import {session} from './api';

const views=new Map<string,{state:unknown;scrollY:number}>();
window.history.scrollRestoration='manual';
window.addEventListener('sessionchange',()=>{if(!session)views.clear();});

export function useListView<T>(scope:string) {
  const key=`${scope}:${useLocation().key}`;
  const navigation=useNavigationType();
  const [saved]=useState(()=>navigation==='POP'?views.get(key):undefined);
  const current=useRef<{state:T;scrollY:number}>(null);
  const restored=useRef(false);

  function useSnapshot(state:T,ready=true) {
    useLayoutEffect(()=>{
      if(current.current)current.current.state=state;
      else current.current={state,scrollY:saved?.scrollY??0};
    },[state,saved]);

    useLayoutEffect(()=>{
      if(!ready||!current.current)return;
      const snapshot=current.current;
      if(!restored.current){
        window.scrollTo({top:snapshot.scrollY,behavior:'instant'});
        restored.current=true;
      }
      if(session){
        snapshot.scrollY=window.scrollY;
        views.delete(key);
        views.set(key,snapshot);
        if(views.size>24){
          const oldest=views.keys().next().value;
          if(oldest!==undefined)views.delete(oldest);
        }
      }
      let frame=0;
      let pendingY=window.scrollY;
      function captureScroll() {
        pendingY=window.scrollY;
        if(frame)return;
        frame=requestAnimationFrame(()=>{frame=0;snapshot.scrollY=pendingY;});
      }
      function captureClick() {
        pendingY=window.scrollY;
        snapshot.scrollY=pendingY;
      }
      window.addEventListener('scroll',captureScroll,{passive:true});
      document.addEventListener('click',captureClick,true);
      return ()=>{
        window.removeEventListener('scroll',captureScroll);
        document.removeEventListener('click',captureClick,true);
        if(frame){cancelAnimationFrame(frame);snapshot.scrollY=pendingY;}
      };
    },[key,ready]);
  }

  return {initial:saved?.state as T|undefined,useSnapshot};
}
