package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/util/ptr"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
)

var AllCommands = []commands.CommandHandler{
	SendStateCommand,
	ChallengeCommand,
	NewRoomCommand,
	NewRequestDMCommand,
	NewRequestGroupCommand,
	GhostsCommand,
	MessagesCommand,
	KickMeCommand,
	FileCommand,
	CatCommand,
	CatAvatarCommand,
	UnresolvedMediaCommand,
}

// UnresolvedMediaCommand generates a placeholder media message based on an unresolved
// Instagram reel card, so the explicit resolve-on-tap flow can be exercised without Instagram.
//
// The message is queued through the normal remote event pipeline rather than sent with
// e.Bot.SendMessage, because the resolver looks the event up in the bridge's message database and
// bot-sent messages never land there.
var UnresolvedMediaCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		mode := unresolvedModeImage
		if len(e.Args) > 0 {
			mode = strings.ToLower(e.Args[0])
		}
		if !slices.Contains(unresolvedModes, mode) {
			e.Reply("Unknown mode %q, expected one of: %s", mode, strings.Join(unresolvedModes, ", "))
			return
		}
		var mediaType string
		switch mode {
		case unresolvedModeImage:
			mediaType = "image"
		case unresolvedModeVideo, unresolvedModeSlow:
			mediaType = "video"
		}

		login := e.User.GetDefaultLogin()
		if login == nil {
			e.Reply("No login to generate unresolved media for")
			return
		}

		// Commands are usually typed in the management room, which is not a portal. Rather than
		// making the caller go find a portal first, generate one — same as new-room.
		portal := e.Portal
		if portal == nil {
			var err error
			portal, err = generatePortal(e.Ctx, e.Bridge, login, 1)
			if err != nil {
				e.Reply("Failed to create a portal to put the placeholder in: %s", err)
				return
			}
			e.Reply("Not in a portal, created %s", portal.MXID)
		}

		// The preview a real bridge would have received inline with the card.
		catDesc, err := searchCat(e.Ctx)
		if err != nil {
			e.Reply("Failed to find a preview image: %s", err)
			return
		}
		mediaMime, mediaData, err := getCat(e.Ctx, catDesc.URL)
		if err != nil {
			e.Reply("Failed to fetch a preview image: %s", err)
			return
		}
		url, file, err := e.Bot.UploadMedia(e.Ctx, portal.MXID, mediaData, "preview"+extensionForMime(mediaMime), mediaMime)
		if err != nil {
			e.Reply("Failed to upload the preview image: %s", err)
			return
		}

		messageID := unresolvedMessageID(mode)
		externalURL := fakeExternalURL(messageID)
		// Caption with the link as a trailing anchor, matching how the Instagram connector builds
		// it — clients read the link out of this rather than from external_url.
		caption := fmt.Sprintf("<strong>dummybridge</strong><p>Unresolved %s placeholder</p><p><a href=\"%s\">%s</a></p>",
			mode, externalURL, externalURL)
		content := &event.MessageEventContent{
			MsgType:       event.MsgImage,
			URL:           url,
			File:          file,
			Body:          fmt.Sprintf("dummybridge\nUnresolved %s placeholder\n%s", mode, externalURL),
			Format:        event.FormatHTML,
			FormattedBody: caption,
			Info: &event.FileInfo{
				MimeType: mediaMime,
				Size:     len(mediaData),
				Width:    catDesc.Width,
				Height:   catDesc.Height,
			},
		}

		login.QueueRemoteEvent(&simplevent.Message[any]{
			EventMeta: simplevent.EventMeta{
				Type:        bridgev2.RemoteEventMessage,
				PortalKey:   portal.PortalKey,
				Sender:      bridgev2.EventSender{Sender: networkid.UserID(login.ID), IsFromMe: false},
				Timestamp:   time.Now(),
				StreamOrder: time.Now().UnixNano(),
			},
			ID: messageID,
			ConvertMessageFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, _ any) (*bridgev2.ConvertedMessage, error) {
				return &bridgev2.ConvertedMessage{
					Parts: []*bridgev2.ConvertedMessagePart{{
						Type:    event.EventMessage,
						Content: content,
						Extra: map[string]any{
							"external_url": externalURL,
							"com.beeper.unresolved_media": &unresolvedMediaContent{
								Kind:      "permanent",
								MediaType: mediaType,
								Base:      filterUnresolvedMediaContent(content),
							},
						},
					}},
				}, nil
			},
		})

		e.Reply("Queued unresolved media (%s) in %s with message ID %s", mode, portal.MXID, messageID)
	},
	Name: "unresolved-media",
	Help: commands.HelpMeta{
		Description: "Create an unresolved media placeholder that resolves on tap",
		Args:        "[image|video|fail|slow]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}

var DummyHelpsection = commands.HelpSection{
	Name:  "Dummy",
	Order: 99,
}

var SendStateCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		if len(e.Args) == 0 {
			e.Reply("Missing state argument")
			return
		}

		stateEvent := status.BridgeStateEvent(e.Args[0])
		e.User.GetDefaultLogin().BridgeState.Send(status.BridgeState{StateEvent: stateEvent})

		e.Reply("Generated states")
	},
	Name: "send-state",
	Help: commands.HelpMeta{
		Description: "Send bridge states",
		Args:        "[sevent]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}

var NewRoomCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		login := e.User.GetDefaultLogin()
		portal, err := generatePortal(e.Ctx, e.Bridge, login, 1)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		e.Reply("Created portal %s with members", portal.MXID)
	},
	Name: "new-room",
	Help: commands.HelpMeta{
		Description: "Create a new room, optionally with members and messages",
		Args:        "[nmembers] [nmsgs]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}

var GhostsCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		if e.Portal == nil {
			e.Reply("Can only generate ghosts within a portal")
			return
		}

		var nGhosts uint64
		if len(e.Args) > 0 {
			nGhosts, _ = strconv.ParseUint(e.Args[0], 10, 16)
		}
		if nGhosts < 1 {
			nGhosts = 1
		}

		for i := 0; i < int(nGhosts); i++ {
			userID := randomUserID()
			ghost, err := e.Bridge.GetGhostByID(e.Ctx, userID)
			if err != nil {
				e.Reply(err.Error())
				return
			}
			err = ghost.Intent.EnsureJoined(e.Ctx, e.Portal.MXID)
			if err != nil {
				e.Reply(err.Error())
				return
			}
		}

		e.Reply("Generated %d ghosts", nGhosts)
	},
	Name: "ghosts",
	Help: commands.HelpMeta{
		Description: "Create ghosts to a room",
		Args:        "[nghosts]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}

var MessagesCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		if e.Portal == nil {
			e.Reply("Can only generate messages within a portal")
			return
		}

		var nMessages uint64
		if len(e.Args) > 0 {
			nMessages, _ = strconv.ParseUint(e.Args[0], 10, 16)
		}
		if nMessages < 1 {
			nMessages = 1
		}

		members, err := e.Bridge.Matrix.GetMembers(e.Ctx, e.Portal.MXID)
		if err != nil {
			e.Reply(err.Error())
			return
		}
		for member, evt := range members {
			if evt.Membership != event.MembershipJoin {
				continue
			}

			e.Reply(member.String())
		}

		e.Reply("Generated %d messages", nMessages)
	},
	Name: "messages",
	Help: commands.HelpMeta{
		Description: "Create messages in a room",
		Args:        "[nmsgs]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}

var KickMeCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		if e.Portal == nil {
			e.Reply("Can only do this within a portal")
			return
		}
		login := e.User.GetDefaultLogin()
		if login == nil {
			e.Reply("No login")
			return
		}

		reason := strings.TrimSpace(strings.Join(e.Args, " "))

		// Use the bridge bot as the Matrix sender for the membership update.
		// This simulates the user being kicked (not voluntarily leaving).
		eventMeta := simplevent.EventMeta{
			Type:      bridgev2.RemoteEventChatInfoChange,
			PortalKey: e.Portal.PortalKey,
			Sender:    bridgev2.EventSender{IsFromMe: false},
			Timestamp: time.Now(),
			// Unique-ish ordering for this fake event.
			StreamOrder: time.Now().UnixNano(),
		}

		memberEventExtra := map[string]any(nil)
		if reason != "" {
			memberEventExtra = map[string]any{"reason": reason}
		}

		changes := &bridgev2.ChatMemberList{MemberMap: bridgev2.ChatMemberMap{}}
		changes.MemberMap.Set(bridgev2.ChatMember{
			EventSender: bridgev2.EventSender{
				IsFromMe:    true,
				SenderLogin: login.ID,
				Sender:      networkid.UserID(login.ID),
			},
			Membership:       event.MembershipLeave,
			PowerLevel:       ptr.Ptr(50),
			MemberEventExtra: memberEventExtra,
		})

		login.QueueRemoteEvent(&simplevent.ChatInfoChange{
			EventMeta: eventMeta,
			ChatInfoChange: &bridgev2.ChatInfoChange{
				MemberChanges: changes,
			},
		})

		if reason == "" {
			e.Reply("Simulated being kicked (self membership -> leave)")
		} else {
			e.Reply("Simulated being kicked (self membership -> leave). Reason: %s", reason)
		}
	},
	Name: "kick-me",
	Help: commands.HelpMeta{
		Description: "Simulate being kicked from this chat (self leave state, chat still exists)",
		Args:        "[reason...]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}

var FileCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		e.Reply("Generating file event in this room")

		var mediaData []byte
		mediaData = []byte("Test text file")
		mediaName := "test.txt"
		mediaMime := "text/plain"

		url, fi, err := e.Bot.UploadMedia(e.Ctx, e.RoomID, mediaData, mediaName, mediaMime)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		content := event.Content{
			Parsed: &event.MessageEventContent{
				MsgType: event.MsgFile,
				URL:     url,
				Body:    "Caption for file " + mediaName,
				Info: &event.FileInfo{
					Size:     len(mediaData),
					MimeType: mediaMime,
				},
				File: fi,
			},
		}

		resp, err := e.Bot.SendMessage(e.Ctx, e.RoomID, event.EventMessage, &content, nil)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		e.Reply(resp.EventID.String())
	},
	Name: "file",
	Help: commands.HelpMeta{
		Description: "Create boring file events in room",
		Section:     DummyHelpsection,
	},
}

var catpions []string = []string{
	"You’ve cat to be kitten me!",
	"I’m feline fine!",
	"That was a total cat-astrophe.",
	"Cut the cat-itude!",
	"Let's go to Pawbucks and grab a few cat-puccinos.",
	"Meow you doing?",
	"My cat got fined for littering.",
	"You’re the cat’s paw-jamas!",
	"Meow you’re talking!",
	"I’m just kitten around.",
	"My cat sure is purr-suasive.",
	"How do you like me meow?",
	"Want a meowtini? Shaken, not purred, of course.",
	"Turn up the mewsic and let’s get this pawty started!",
	"Stop stressing meowt!",
	"These puns are just hiss-terical!",
	"My cat is often confused. You could say he gets pretty purr-plexed.",
	"Now wait just a meowment…",
	"My purr-fect cat thinks everyone is in-fur-rior to them!",
	"Let me put my thinking cat on.",
	"You're going to be my feline friend fur-ever!",
	"Don’t fur-get to buy more catnip!",
	"Looking good, feline good.",
	"My cat is going down in hiss-story as the best cat ever.",
	"Stop fighting! Just hiss and make up.",
	"Press paws and live in the meow.",
	"I love you, meow and forever.",
	"It was meant to be. You could say it was kitten in the stars.",
	"My cat has quite the purr-sonality!",
	"You're as purr-ty as a picture!",
	"With the right catitude, anything is pawsible!",
	"I can tell you have a secret. It’s kitten all over your face!",
	"I’m litter-ly in love with you.",
	"Happy purr-thday!",
	"I’m a total cat purr-son.",
	"Pass the paw-pcorn, please.",
}

var catClient http.Client = http.Client{
	Timeout: 10 * time.Second,
}

type catDesc struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func searchCat(ctx context.Context) (catDesc, error) {
	// this is only for individual testing so we're not using the authenticated API
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.thecatapi.com/v1/images/search", nil)
	if err != nil {
		return catDesc{}, err
	}

	resp, err := catClient.Do(req)
	if err != nil {
		return catDesc{}, err
	}

	var catDescs []catDesc
	err = json.NewDecoder(resp.Body).Decode(&catDescs)
	if len(catDescs) > 0 {
		return catDescs[0], err
	}

	return catDesc{}, err
}

func getCat(ctx context.Context, url string) (string, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, err
	}

	resp, err := catClient.Do(req)
	if err != nil {
		return "", nil, err
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, err
	}

	return resp.Header.Get("Content-Type"), data, nil
}

var CatCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		e.Log.Debug().Msg("Searching for cat")

		catDesc, err := searchCat(e.Ctx)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		mediaMime, mediaData, err := getCat(e.Ctx, catDesc.URL)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		mediaName := catDesc.ID
		if strings.Contains(mediaMime, "png") {
			mediaName = mediaName + ".png"
		} else if strings.Contains(mediaMime, "jp") {
			mediaName = mediaName + ".jpg"
		} else if strings.Contains(mediaMime, "gif") {
			mediaName = mediaName + ".gif"
		} else if !strings.HasPrefix(mediaMime, "image/") {
			e.Reply("Failed to get a cat: %s", mediaMime)
			return
		}

		e.Log.Debug().Msg("Uploading cat")
		url, fi, err := e.Bot.UploadMedia(e.Ctx, e.RoomID, mediaData, mediaName, mediaMime)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		catpion := catpions[rand.Intn(len(catpions)-1)]
		content := event.Content{
			Parsed: &event.MessageEventContent{
				MsgType: event.MsgImage,
				URL:     url,
				Body:    catpion,
				Info: &event.FileInfo{
					Size:     len(mediaData),
					Width:    catDesc.Width,
					Height:   catDesc.Height,
					MimeType: mediaMime,
				},
				File: fi,
			},
		}

		e.Log.Debug().Msg("Sending cat")

		e.Reply(catpion)
		_, err = e.Bot.SendMessage(e.Ctx, e.RoomID, event.EventMessage, &content, nil)
		if err != nil {
			e.Reply(err.Error())
			return
		}
	},
	Name: "cat",
	Help: commands.HelpMeta{
		Description: "You know if you need one",
		Section:     DummyHelpsection,
	},
}

var CatAvatarCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		e.Log.Debug().Msg("Searching for cat")

		catDesc, err := searchCat(e.Ctx)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		mediaMime, mediaData, err := getCat(e.Ctx, catDesc.URL)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		mediaName := catDesc.ID
		if strings.Contains(mediaMime, "png") {
			mediaName = mediaName + ".png"
		} else if strings.Contains(mediaMime, "jp") {
			mediaName = mediaName + ".jpg"
		} else if strings.Contains(mediaMime, "gif") {
			mediaName = mediaName + ".gif"
		} else if !strings.HasPrefix(mediaMime, "image/") {
			e.Reply("Failed to get a cat: %s", mediaMime)
			return
		}

		e.Log.Debug().Msg("Uploading cat")
		url, _, err := e.Bot.UploadMedia(e.Ctx, e.RoomID, mediaData, mediaName, mediaMime)
		if err != nil {
			e.Reply(err.Error())
			return
		}

		e.Log.Debug().Msg("Sending cat state")
		content := event.Content{
			Parsed: &event.RoomAvatarEventContent{
				URL: url,
			},
		}
		_, err = e.Bot.SendState(e.Ctx, e.RoomID, event.StateRoomAvatar, "", &content, time.Now())
		if err != nil {
			e.Reply(err.Error())
			return
		}
	},
	Name: "cat-avatar",
	Help: commands.HelpMeta{
		Description: "Make this room look like a cat",
		Section:     DummyHelpsection,
	},
}
