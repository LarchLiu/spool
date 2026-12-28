package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import spoolnet.Client;

/** 用模拟传输验证同一登录客户端的实际所有权与共享错误契约。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
public class NativeClientLeaseTest {
    @Test public void standaloneLeaseOutlivesTheUiAndConcurrentCloseReleasesTheSameClientOnce() throws Exception {
        ServerConnections<Client> connections = new ServerConnections<>();
        Client client = new Client("unused", "https://fixture.invalid");
        MainActivityGoalTest.ShadowClient shadow = org.robolectric.shadow.api.Shadow.extract(client);
        NativeClientLease lease = NativeClientLease.acquireStandalone(RuntimeEnvironment.getApplication(), connections, client);
        assertSame(client, lease.client()); NativeClientLease.releaseOwner(connections, client);
        assertEquals(0, shadow.closes);
        var workers = Executors.newFixedThreadPool(4);
        try {
            List<java.util.concurrent.Future<?>> close = new ArrayList<>();
            for (int i = 0; i < 12; i++) close.add(workers.submit(lease::close));
            for (var done : close) done.get(5, TimeUnit.SECONDS);
        } finally { workers.shutdownNow(); assertTrue(workers.awaitTermination(5, TimeUnit.SECONDS)); lease.close(); }
        assertEquals(1, shadow.closes); assertFalse(connections.owns(client));
        assertThrows(java.io.IOException.class, () -> lease.request("/me", null, "csrf", "en"));
    }

    @Test public void aRoutedLeaseKeepsBothTheSessionAndDeviceUntilItsLastOwnerReleasesIt() throws Exception {
        ServerConnections<Client> connections = new ServerConnections<>();
        Client device = new Client("unused", "https://fixture.invalid");
        List<Client> closed = new ArrayList<>();
        Client session = connections.open("device", new ServerConnections.Factory<>() {
            public Client device() { return device; }
            public Client session(Client value) { assertSame(device, value); return new Client("unused", "https://fixture.invalid"); }
            public void close(Client value) { closed.add(value); }
        });
        NativeClientLease lease = NativeClientLease.acquire(RuntimeEnvironment.getApplication(), connections, session);
        try { connections.close(session); assertTrue(closed.isEmpty()); assertSame(session, lease.client()); }
        finally { lease.close(); }
        assertEquals(List.of(session, device), closed);
        assertThrows(java.io.IOException.class, () -> NativeClientLease.acquire(RuntimeEnvironment.getApplication(), connections, session));
    }

    @Test public void requestsRetainTheMethodBodyLocaleAndStructuredAuthorizationErrors() throws Exception {
        ServerConnections<Client> connections = new ServerConnections<>();
        Client client = new Client("unused", "https://fixture.invalid");
        MainActivityGoalTest.ShadowClient shadow = org.robolectric.shadow.api.Shadow.extract(client);
        shadow.responses = call -> "{status:403,body:'{error:\"Denied\",code:\"not_authorized\"}'}";
        try (NativeClientLease lease = NativeClientLease.acquireStandalone(RuntimeEnvironment.getApplication(), connections, client)) {
            MainActivity.ApiFailure denied = assertThrows(MainActivity.ApiFailure.class,
                    () -> lease.request("/adb", new JSONObject().put("port", 4000), "token", "zh-CN"));
            assertEquals(403, denied.status); assertEquals("not_authorized", denied.code); assertEquals("Denied", denied.getMessage());
            var call = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
            assertEquals(List.of("POST", "/api/adb", "{\"port\":4000}", "token", "zh-CN"), call);
            shadow.responses = ignored -> "{status:200,body:'{available:true}'}";
            assertTrue(((JSONObject) lease.request("/adb", null, "token", "en")).getBoolean("available"));
        } finally { NativeClientLease.releaseOwner(connections, client); }
    }

    @Test public void invalidBodiesAndMissingClientsUseTheExistingErrorContract() throws Exception {
        MainActivity.ApiFailure error = assertThrows(MainActivity.ApiFailure.class,
                () -> NativeClientRequest.decode("{status:502,body:''}", "en"));
        assertEquals(502, error.status); assertEquals("The server returned an invalid response", error.getMessage());
        assertThrows(java.io.IOException.class, () -> NativeClientRequest.request(null, "/me", null, "", "en"));
    }
}
