"use client";

import {useCallback, type ReactNode} from "react";
import {X} from "lucide-react";
import {Button} from "./ui";

export function Modal({title,children,close,minimal=false}:{title:string;children:ReactNode;close:()=>void;minimal?:boolean}){
  const mount=useCallback((dialog:HTMLDialogElement|null)=>{
    if(!dialog)return;
    const trigger=document.activeElement;
    dialog.showModal();
    return ()=>{
      dialog.close();
      if(trigger instanceof HTMLElement&&trigger.isConnected)trigger.focus();
    };
  },[]);
  return <dialog className={minimal?"modal command-dialog":"modal"} ref={mount} onCancel={e=>{e.preventDefault();close();}} aria-label={title}>
    {!minimal&&<div className="panel-head"><h2>{title}</h2><Button variant="ghost" className="icon" aria-label="Close" onClick={close}><X size={20}/></Button></div>}
    <div className="modal-body">{children}</div>
  </dialog>;
}
