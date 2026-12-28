package api

import (
 "project/internal/brokercommands"
 "project/pkg/endpoint"
 "project/pkg/global"
)

// These routes intentionally accept only a live managed plugin runtime identity.
// No caller-provided tenant, service, route, credential or destination is trusted.
func PluginClaimCommand(c *endpoint.Call){pluginCommandExecution(c,false)}
func PluginCompleteCommand(c *endpoint.Call){pluginCommandExecution(c,true)}
func pluginCommandExecution(c *endpoint.Call,complete bool){
 id,ok:=pluginRuntimeIdentity(c);if !ok{return}
 c.Header("Cache-Control","no-store")
 var req brokercommands.PluginExecutionRequest
 if !BindAndValidate(c,&req){return}
 store:=brokercommands.New(global.DB)
 var out brokercommands.PluginExecutionResult
 var err error
 if complete{out,err=store.PluginComplete(c.Request.Context(),*id,req)}else{out,err=store.PluginClaim(c.Request.Context(),*id,req)}
 // Deliberately indistinguishable for all untrusted scope/identity/route errors;
 // no raw DB errors, identifiers, secrets or command bodies in response.
 if err!=nil{scopeDenied(c);return}
 c.Set("data",out)
}
