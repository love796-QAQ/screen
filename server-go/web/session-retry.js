/* Shared retry timing. Only read-only connection attempts are scheduled. */
(function(){
  'use strict';
  function unavailable(error){return [401,403,404,410].includes(error?.status)&&!(error.status===404&&/file unavailable/i.test(error.message))}
  function transient(error){return !navigator.onLine||error?.name==='TypeError'||error?.code==='auth_unavailable'||error?.status>=500}
  function automatic(){return RemoteOpsAuth.read().securitySettings?.autoReconnect!==false}
  class Retry {
    constructor(){this.timer=0;this.delay=1000}
    cancel(){clearTimeout(this.timer);this.timer=0}
    reset(){this.cancel();this.delay=1000}
    schedule(callback){
      if(this.timer||!automatic()||!navigator.onLine)return;
      const delay=this.delay;this.delay=Math.min(15000,delay*2);
      this.timer=setTimeout(()=>{this.timer=0;callback()},delay);
    }
  }
  window.RemoteSessionRetry={Retry,unavailable,transient,automatic};
})();
