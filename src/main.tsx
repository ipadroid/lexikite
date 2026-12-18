import React from 'react'
import { createRoot } from 'react-dom/client'
import AuthGate from './AuthGate'
import AdminApp from './AdminApp'
import { ErrorBoundary } from './app/ErrorBoundary'
import { initTheme } from './theme'
import './style.css'
import './study-deck.css'
import './typing-practice.css'
import './library.css'
import './theme.css'
// 主题覆盖层必须最后引入，才能盖住所有组件样式。
import './theme-overrides.css'

const isAdminPath = window.location.pathname === '/admin' || window.location.pathname.startsWith('/admin/')
initTheme()
createRoot(document.getElementById('root')!).render(
  <React.StrictMode><ErrorBoundary>{isAdminPath ? <AdminApp /> : <AuthGate />}</ErrorBoundary></React.StrictMode>,
)

if ('serviceWorker' in navigator) {
  if (import.meta.env.PROD) window.addEventListener('load', () => {
    const showUpdate=()=>{if(document.getElementById('wordy-update-notice'))return;const notice=document.createElement('div');notice.id='wordy-update-notice';notice.setAttribute('role','status');notice.className='update-notice';const label=document.createElement('span');label.textContent='新版本已准备好';const button=document.createElement('button');button.textContent='刷新更新';button.onclick=()=>window.location.reload();notice.append(label,button);document.body.append(notice)};
    const controlled=Boolean(navigator.serviceWorker.controller);
    navigator.serviceWorker.addEventListener('controllerchange',()=>{if(controlled)showUpdate()});
    void navigator.serviceWorker.register('/sw.js',{updateViaCache:'none'}).then(registration=>{if(registration.waiting&&controlled)showUpdate();void registration.update().catch(()=>{})}).catch(()=>{});
  })
  else void navigator.serviceWorker.getRegistrations().then(registrations => Promise.all(registrations.map(registration => registration.unregister())))
}
