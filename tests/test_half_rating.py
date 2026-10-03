from test_state_imports import setup


def test_half_steps_persist_and_invalid_values_cannot_change_saved_rating(environment):
    client, _, _, assets = setup(environment)
    path = f"/api/assets/{assets['second.wav']}/preferences"
    result = client.patch(path, json={'expected_version': 0, 'rating': 4.5})
    assert result.status_code == 200 and result.json()['rating'] == 4.5
    for value in (1.25, '4.5', True, -0.5, 5.5):
        assert client.patch(path, json={'expected_version': 1, 'rating': value}).status_code == 422
    assert client.get(path).json()['rating'] == 4.5
