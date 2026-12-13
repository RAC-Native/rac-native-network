// rnn-player: a host or a guest with no game, on the engine's own LobbyModel and Directory, as a game uses them.
//   rnn-player host NETWORK GAME_ID NAME [relayed]   lists NAME, starts when a guest is ready
//   rnn-player join NETWORK GAME_ID NAME [relayed]   waits for NAME on the list and joins it
// Both then exchange 100 reliable messages through the session and print "DONE <direct|relayed>". "relayed": no direct path.
#include <rac/net/directory.h>
#include <rac/net/lobby.h>

#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <thread>

using namespace rac::net;

namespace {
constexpr uint16_t kMessage = 300;
constexpr int kMessages = 100;
constexpr uint64_t kSecond = 1'000'000;

uint64_t now() {
    using namespace std::chrono;
    return static_cast<uint64_t>(duration_cast<microseconds>(steady_clock::now().time_since_epoch()).count());
}

int message(const SessionEvent& e) { return e.kind == SessionEvent::Kind::kMessage && e.type == kMessage ? 1 : 0; }

// hosts or joins once the directory allows it; true: the lobby has begun
bool begin(bool host, const std::string& name, Directory& network, LobbyModel& lobby) {
    if (network.state() != Directory::State::kReady) return false;
    if (host) {
        lobby.set_relay(network.relay());
        HostOptions o;
        o.local_names = {"Ratchet"};
        o.name = name;
        o.lan = false;
        return lobby.host(o, now());
    }
    network.browse(true);
    for (const DirectoryGame& g : network.games())
        if (g.name == name && g.joinable()) return lobby.join_code(network.join_code(g), {"Clank"}, now());
    return false;
}

void publish(const std::string& name, Directory& network, LobbyModel& lobby) {
    DirectoryEntry e;
    e.name = name;
    e.mode = "e2e";
    e.code = lobby.full_code();
    e.players = static_cast<int>(lobby.rows().size());
    e.max_players = 2;
    e.playing = lobby.state() == LobbyState::kRunning;
    network.publish(e);
}
}  // namespace

int main(int argc, char** argv) {
    if (argc < 5) return 2;
    const bool host = !std::strcmp(argv[1], "host");
    const std::string name = argv[4];
    const Hello hello{static_cast<uint32_t>(std::atoi(argv[3])), "rnn-player", {{"sim:rnn-player-1", 1, true}}};

    DirectoryConfig directory;
    directory.hello = hello;
    directory.server = argv[2];
    directory.refresh_us = kSecond / 2;
    Directory network(std::move(directory));
    LobbyConfig config;
    config.hello = hello;
    config.punching = argc < 6;
    LobbyModel lobby(config);

    int got = 0, sent = 0;
    bool begun = false, ready = false, direct = false;
    const uint64_t start = now();
    uint64_t done = 0;
    while (!done || now() - done < kSecond) {  // a second more, for the other side's last messages
        const bool ended = lobby.state() == LobbyState::kEnded;
        if (done && ended) break;
        if (ended || now() - start > 30 * kSecond) {
            std::printf("FAILED lobby %d why %d %s; network %s %s; %d of %d\n", static_cast<int>(lobby.state()),
                        static_cast<int>(lobby.end().why), lobby.end().detail.c_str(), network.problem().c_str(),
                        network.publish_problem().c_str(), got, kMessages);
            return 1;
        }
        network.update(now());
        if (!begun) begun = begin(host, name, network, lobby);
        if (begun && host) publish(name, network, lobby);
        SessionEvent e;
        if (lobby.state() == LobbyState::kRunning) {
            Session& session = *lobby.session();
            if (sent < kMessages && session.send(kAllMembers, Channel::kReliable, kMessage, &sent, sizeof sent)) ++sent;
            session.update(now());
            while (session.poll(e)) got += message(e);
            lobby.update(now());
            for (const LobbyRow& r : lobby.rows()) direct |= !r.local && r.direct;
            if (!done && got == kMessages && sent == kMessages) done = now();
        } else if (begun) {
            lobby.update(now());
            while (lobby.poll(e)) got += message(e);  // the other side's first can arrive together with the start
            const bool in = lobby.state() == LobbyState::kHosting || lobby.state() == LobbyState::kLobby;
            if (in && !ready) ready = lobby.set_ready(true);
            if (in && host && lobby.rows().size() == 2 && lobby.rows()[0].ready && lobby.rows()[1].ready) lobby.start(7);
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(2));
    }
    std::printf("DONE %s\n", direct ? "direct" : "relayed");
    return 0;
}
